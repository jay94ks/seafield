// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
)

// NodeSfcdLogsMaxBytes bounds the log lines in one NodeSfcdLogsPage.
const NodeSfcdLogsMaxBytes = 96 << 10

// NodeSfcdLogsEncodedBytes bounds one NodeSfcdLogsPage as JSON. The page
// travels in one SFCP User reply frame (128 KiB with the reply around it),
// and JSON escapes a log line's quotes and <>& again, up to six bytes for
// one, so the encoded size is what is bounded, not only the line bytes.
const NodeSfcdLogsEncodedBytes = 100 << 10

// NodeSfcdLogsQuery reads one server's sfcd log ring
// (devel/design/diagnostics.md C1): the lines sfcd keeps in memory only,
// debug lines included. It needs that server's diagnostics-read grant.
// Zero fields select everything from the oldest line still kept.
type NodeSfcdLogsQuery struct {
	Node string
	// After continues from the Next of an earlier page.
	After uint64 `json:",omitempty"`
	// Since is an RFC3339 time; only lines at or after it.
	Since string `json:",omitempty"`
	// Subs are feature names (logsub.Names), sorted; empty is every one.
	Subs []string `json:",omitempty"`
	// Level is the lowest level: debug, info (the default), warn or error.
	Level string `json:",omitempty"`
}

// SfcdLogLevels are the levels a NodeSfcdLogsQuery may name.
var SfcdLogLevels = []string{"debug", "info", "warn", "error"}

func (q NodeSfcdLogsQuery) Valid() bool {
	if !lifecycle.ValidID(q.Node) || q.Level != "" && !slices.Contains(SfcdLogLevels, q.Level) {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, q.Since); q.Since != "" && err != nil {
		return false
	}
	if len(q.Subs) > len(logsub.Names) || !slices.IsSorted(q.Subs) || len(slices.Compact(slices.Clone(q.Subs))) != len(q.Subs) {
		return false
	}
	for _, s := range q.Subs {
		if s == string(logsub.All) || !logsub.Valid(s) {
			return false
		}
	}
	return true
}

// RingQuery is q as a logsub ring query.
func (q NodeSfcdLogsQuery) RingQuery() logsub.Query {
	rq := logsub.Query{After: q.After, MaxBytes: NodeSfcdLogsMaxBytes}
	if q.Since != "" {
		rq.Since, _ = time.Parse(time.RFC3339Nano, q.Since)
	}
	for _, s := range q.Subs {
		rq.Subs = append(rq.Subs, logsub.Sub(s))
	}
	_ = rq.MinLevel.UnmarshalText([]byte(q.Level)) // "" stays info
	return rq
}

// NodeSfcdLogsRead is what the entry server sends to the server whose
// ring is read: the checked diagnostics read and the query.
type NodeSfcdLogsRead struct {
	Read  NodeDiagnosticsRead
	Query NodeSfcdLogsQuery
}

func (r NodeSfcdLogsRead) Valid() bool {
	return r.Query.Valid() && r.Read.Node == r.Query.Node && r.Read.Purpose == NodeReadDiagnostics
}

// NodeSfcdLogLine is one ring line: the record as one JSON object, as
// sfcd's JSON handler wrote it (time, level, sub, msg and attributes). It
// is text, not raw JSON, so a line cut at the ring's limit still travels.
type NodeSfcdLogLine struct {
	Seq  uint64
	Line string
	// Cut says Line was longer than a whole page and is only its start.
	Cut bool `json:",omitempty"`
}

// NodeSfcdLogsPage is one page of a server's sfcd log ring. Next is the
// cursor for the following page. Gap says lines after After were dropped
// from the ring before they were read; More says this page stopped at its
// byte limit.
type NodeSfcdLogsPage struct {
	Schema uint8
	Node   string
	Lines  []NodeSfcdLogLine
	Next   uint64
	Gap    bool `json:",omitempty"`
	More   bool `json:",omitempty"`
}

// NodeSfcdLogsPageOf turns a ring page into the reply.
func NodeSfcdLogsPageOf(node string, p logsub.Page) NodeSfcdLogsPage {
	out := NodeSfcdLogsPage{Schema: 1, Node: node, Lines: make([]NodeSfcdLogLine, 0, len(p.Entries)), Next: p.Next, Gap: p.Gap, More: p.More}
	for _, e := range p.Entries {
		// JSON would turn invalid UTF-8 into U+FFFD (3 bytes for 1), so
		// drop it first: the size counted here is the size received.
		line := NodeSfcdLogLine{Seq: e.Seq, Line: strings.ToValidUTF8(string(e.Line), "")}
		// The ring returns a line longer than the page alone; cut it, on
		// a character boundary, so every page stays within
		// NodeSfcdLogsMaxBytes.
		if len(line.Line) > NodeSfcdLogsMaxBytes {
			n := NodeSfcdLogsMaxBytes
			for n > 0 && !utf8.RuneStart(line.Line[n]) {
				n--
			}
			line.Line, line.Cut = line.Line[:n], true
		}
		out.Lines = append(out.Lines, line)
	}
	fitEncoded(&out)
	return out
}

// fitEncoded drops lines from the end of p, or cuts a lone line shorter,
// until p as JSON is at most NodeSfcdLogsEncodedBytes. A dropped line is
// left for the next page (More, Next before it).
func fitEncoded(p *NodeSfcdLogsPage) {
	empty := *p
	empty.Lines = []NodeSfcdLogLine{}
	base, _ := json.Marshal(empty)
	size := len(base)
	for i, line := range p.Lines {
		raw, _ := json.Marshal(line)
		if size+len(raw)+1 <= NodeSfcdLogsEncodedBytes {
			size += len(raw) + 1
			continue
		}
		if i > 0 {
			p.Lines, p.Next, p.More = p.Lines[:i], p.Lines[i-1].Seq, true
			return
		}
		// One line alone is too long once escaped: keep a shorter start.
		for size+len(raw)+1 > NodeSfcdLogsEncodedBytes && len(line.Line) > 0 {
			n := len(line.Line) / 2
			for n > 0 && !utf8.RuneStart(line.Line[n]) {
				n--
			}
			line.Line, line.Cut = line.Line[:n], true
			raw, _ = json.Marshal(line)
		}
		p.Lines[0] = line
		size += len(raw) + 1
	}
}

func (p NodeSfcdLogsPage) Valid(q NodeSfcdLogsQuery) bool { return p.Check(q) == nil }

// Check says what makes p unusable as the answer to q, without quoting
// any log text.
func (p NodeSfcdLogsPage) Check(q NodeSfcdLogsQuery) error {
	switch {
	case p.Schema != 1:
		return fmt.Errorf("page format %d is not 1", p.Schema)
	case p.Node != q.Node:
		return fmt.Errorf("the page is of node %q, not %q", p.Node, q.Node)
	case p.Lines == nil:
		return errors.New("the page has no line list")
	}
	size, last := 0, q.After
	for i, line := range p.Lines {
		if line.Seq <= last {
			return fmt.Errorf("line %d has number %d after %d", i, line.Seq, last)
		}
		last, size = line.Seq, size+len(line.Line)
	}
	if size > NodeSfcdLogsMaxBytes {
		return fmt.Errorf("%d bytes of log text, over the %d of one page", size, NodeSfcdLogsMaxBytes)
	}
	if p.Next < last {
		return fmt.Errorf("next cursor %d is before the last line %d", p.Next, last)
	}
	return nil
}
