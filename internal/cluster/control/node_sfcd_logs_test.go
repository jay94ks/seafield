// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub"
)

func TestNodeSfcdLogsQuery(t *testing.T) {
	good := NodeSfcdLogsQuery{Node: "node-a", Since: "2026-11-29T00:00:00Z", Subs: []string{"network", "raft"}, Level: "debug"}
	if !good.Valid() {
		t.Fatal("good query refused")
	}
	for _, bad := range []NodeSfcdLogsQuery{
		{Node: "../x"},
		{Node: "node-a", Level: "trace"},
		{Node: "node-a", Since: "yesterday"},
		{Node: "node-a", Subs: []string{"raft", "network"}},
		{Node: "node-a", Subs: []string{"raft", "raft"}},
		{Node: "node-a", Subs: []string{"all"}},
		{Node: "node-a", Subs: []string{"nope"}},
	} {
		if bad.Valid() {
			t.Fatalf("accepted %+v", bad)
		}
	}
	rq := good.RingQuery()
	if rq.MinLevel != slog.LevelDebug || len(rq.Subs) != 2 || rq.Since.IsZero() || rq.MaxBytes != NodeSfcdLogsMaxBytes {
		t.Fatalf("ring query = %+v", rq)
	}
	if (NodeSfcdLogsQuery{Node: "node-a"}).RingQuery().MinLevel != slog.LevelInfo {
		t.Fatal("default level is not info")
	}

	r := logsub.NewRing(1 << 20)
	r.Write([]byte(`{"time":"2026-11-29T00:00:01Z","level":"DEBUG","sub":"network","msg":"a"}`))
	r.Write([]byte(`{"time":"2026-11-29T00:00:02Z","level":"INFO","sub":"raft","msg":"b"}`))
	page := NodeSfcdLogsPageOf("node-a", r.Read(good.RingQuery()))
	if len(page.Lines) != 2 || !page.Valid(good) || page.Next != 2 {
		t.Fatalf("page = %+v", page)
	}
	if !NodeSfcdLogsPageOf("node-a", r.Read(logsub.Query{After: 2})).Valid(NodeSfcdLogsQuery{Node: "node-a", After: 2}) {
		t.Fatal("empty page invalid")
	}
	long := logsub.NewRing(4 << 20)
	long.Write(append(append([]byte(`{"msg":"`), bytes.Repeat([]byte("x"), NodeSfcdLogsMaxBytes)...), `"}`...))
	q := NodeSfcdLogsQuery{Node: "node-a"}
	if p := NodeSfcdLogsPageOf("node-a", long.Read(q.RingQuery())); len(p.Lines) != 1 || !p.Lines[0].Cut || len(p.Lines[0].Line) != NodeSfcdLogsMaxBytes || !p.Valid(q) {
		t.Fatalf("long line page: %d lines, valid %v", len(p.Lines), p.Valid(q))
	}
	// A cut inside a multi-byte character, and a stray invalid byte, still
	// give a page that is valid after a JSON round trip.
	odd := logsub.NewRing(4 << 20)
	odd.Write(append(append([]byte("{\"msg\":\"x\xff"), bytes.Repeat([]byte("가"), NodeSfcdLogsMaxBytes/3+1)...), `"}`...))
	p := NodeSfcdLogsPageOf("node-a", odd.Read(q.RingQuery()))
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var back NodeSfcdLogsPage
	if err = json.Unmarshal(raw, &back); err != nil || !back.Valid(q) || !back.Lines[0].Cut || back.Lines[0].Line != p.Lines[0].Line {
		t.Fatalf("round trip: valid %v, %v", back.Valid(q), err)
	}
	page.Lines[1].Seq = 1
	if page.Valid(good) {
		t.Fatal("unordered page accepted")
	}
}

// JSON escapes <>& to six bytes each, so a page is bounded by its encoded
// size: later lines wait for the next page, a lone line is cut shorter.
func TestNodeSfcdLogsPageFitsEncoded(t *testing.T) {
	q := NodeSfcdLogsQuery{Node: "node-a"}
	ring := logsub.NewRing(4 << 20)
	for i := 0; i < 10; i++ {
		ring.Write([]byte(`{"msg":"` + strings.Repeat("<", 9<<10) + `"}`))
	}
	p := NodeSfcdLogsPageOf("node-a", ring.Read(q.RingQuery()))
	raw, _ := json.Marshal(p)
	if !p.Valid(q) || len(raw) > NodeSfcdLogsEncodedBytes || !p.More || len(p.Lines) == 0 || p.Next != p.Lines[len(p.Lines)-1].Seq {
		t.Fatalf("page of %d lines, %d bytes, more %v, next %d", len(p.Lines), len(raw), p.More, p.Next)
	}
	lone := logsub.NewRing(4 << 20)
	lone.Write([]byte(`{"msg":"` + strings.Repeat("&", 90<<10) + `"}`))
	p = NodeSfcdLogsPageOf("node-a", lone.Read(q.RingQuery()))
	raw, _ = json.Marshal(p)
	if !p.Valid(q) || len(raw) > NodeSfcdLogsEncodedBytes || len(p.Lines) != 1 || !p.Lines[0].Cut {
		t.Fatalf("lone line: %d bytes, cut %v", len(raw), len(p.Lines) == 1 && p.Lines[0].Cut)
	}
}
