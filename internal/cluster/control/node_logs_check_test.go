// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"
)

// A page the reader cannot use names what is wrong with it.
func TestLogPageCheckNamesTheFault(t *testing.T) {
	sq := NodeSfcdLogsQuery{Node: "node-a"}
	sfcd := NodeSfcdLogsPage{Schema: 1, Node: "node-a", Lines: []NodeSfcdLogLine{{Seq: 2, Line: "x"}}, Next: 2}
	lq := NodeLogsQuery{Node: "node-a", App: "web", Stdout: true}
	logs := NodeLogsPage{Schema: 1, Code: "ok", Node: "node-a", Lines: []NodeLogLine{{Seq: 2, Time: "2026-01-02T03:04:05Z", Data: []byte("x")}}, Next: 2}
	if err := sfcd.Check(sq); err != nil {
		t.Fatal(err)
	}
	if err := logs.Check(lq); err != nil {
		t.Fatal(err)
	}
	wrongNode := sfcd
	wrongNode.Node = "node-b"
	behind := sfcd
	behind.Next = 1
	badTime := logs
	badTime.Lines = []NodeLogLine{{Seq: 2, Time: "yesterday"}}
	for want, err := range map[string]error{
		`the page is of node "node-b"`:   wrongNode.Check(sq),
		"next cursor 1 is before":        behind.Check(sq),
		"has a time that does not parse": badTime.Check(lq),
		"page format 0 is not 1":         NodeLogsPage{}.Check(lq),
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Error(want, err)
		}
	}
}
