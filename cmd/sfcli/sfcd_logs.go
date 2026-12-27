// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
)

// sfcdLogsPoll is how often -f asks again when the ring had nothing new.
const sfcdLogsPoll = time.Second

// sfcdLogsQuery turns the options into a node-sfcd-logs query.
func sfcdLogsQuery(c *cli.Context, t logsTarget) (control.NodeSfcdLogsQuery, int, error) {
	q := control.NodeSfcdLogsQuery{Node: t.Node, Level: t.Level}
	if !lifecycle.ValidID(t.Node) {
		return q, 0, cli.Usagef("%q is not a valid node name", t.Node)
	}
	if t.Name != "" || t.Container != "" || t.App != "" || t.Standalone != "" || t.Instance != "" {
		return q, 0, cli.Usagef("--sfcd reads sfcd's own log; it takes no NAME, --container, --app, --standalone or --instance")
	}
	for _, name := range []string{"tail", "until", "stdout", "stderr", "timestamps"} {
		if c.Set(name) {
			return q, 0, cli.Usagef("--%s does not apply to --sfcd (use --since, --cursor, --sub, --level, --max-bytes, -f)", name)
		}
	}
	if q.Level != "" && !slices.Contains(control.SfcdLogLevels, q.Level) {
		return q, 0, cli.Usagef("--level is one of %s", strings.Join(control.SfcdLogLevels, ", "))
	}
	for _, v := range t.Subs {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			if name == string(logsub.All) || !logsub.Valid(name) {
				return q, 0, cli.Usagef("unknown --sub %q (one of %s)", name, subNames())
			}
			q.Subs = append(q.Subs, name)
		}
	}
	slices.Sort(q.Subs)
	q.Subs = slices.Compact(q.Subs)
	str := func(name string) string { return c.Flags.Lookup(name).Value.String() }
	if c.Set("cursor") {
		n, err := strconv.ParseUint(str("cursor"), 10, 64)
		if err != nil {
			return q, 0, cli.Usagef("--cursor needs a cursor printed by an earlier read")
		}
		q.After = n
	}
	q.Since = str("since")
	// --since also takes a duration back from now, such as 15m.
	if d, err := time.ParseDuration(q.Since); err == nil && d > 0 {
		q.Since = time.Now().Add(-d).UTC().Format(time.RFC3339Nano)
	}
	limit := 0
	if c.Set("max-bytes") {
		n, err := strconv.Atoi(str("max-bytes"))
		if err != nil || n <= 0 {
			return q, 0, cli.Usagef("--max-bytes needs a positive number")
		}
		limit = n
	}
	if !q.Valid() {
		return q, 0, cli.Usagef("--since needs an RFC3339 time or a duration such as 15m")
	}
	return q, limit, nil
}

func subNames() string {
	names := make([]string, len(logsub.Names))
	for i, s := range logsub.Names {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

// sfcdLogs reads a server's sfcd log ring page by page until the end (or,
// with -f, until Ctrl-C).
func (g *globals) sfcdLogs(c *cli.Context, s *session, t logsTarget, follow bool) error {
	q, limit, err := sfcdLogsQuery(c, t)
	if err != nil {
		return err
	}
	// The server answers with the node's id, whatever the query named.
	if q.Node, err = g.node(c, s, q.Node); err != nil {
		return err
	}
	format := g.output.Format()
	if follow && format == cli.YAML {
		return cli.Usagef("-o yaml cannot follow; use -o json")
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if follow {
		ctx, cancel = g.streamContext()
	} else {
		ctx, cancel = g.Deadline(c)
	}
	defer cancel()
	var all []control.NodeSfcdLogLine
	var last control.NodeSfcdLogsPage
	printed := 0
	enc := json.NewEncoder(c.Out)
	for {
		page, err := s.Client.NodeSfcdLogs(ctx, s.Target, s.fresh(ctx).Session, q)
		if err != nil {
			if follow && ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read the sfcd log of node %s: %w", t.Node, err)
		}
		if page.Gap {
			fmt.Fprintln(c.Err, "some lines left sfcd's memory before they could be read")
		}
		if limit > 0 {
			kept := page.Lines
			for i, line := range page.Lines {
				if printed+len(line.Line) > limit {
					kept = page.Lines[:i]
					break
				}
				printed += len(line.Line)
			}
			if len(kept) < len(page.Lines) {
				page.Next, page.More, printed = page.Lines[len(kept)].Seq-1, true, limit
				page.Lines = kept
			}
		}
		switch format {
		case cli.JSON:
			if err := enc.Encode(page); err != nil {
				return err
			}
		case cli.YAML:
			all = append(all, page.Lines...)
		default:
			for _, line := range page.Lines {
				if line.Cut {
					fmt.Fprintf(c.Out, "%s ... (cut: longer than one page)\n", line.Line)
					continue
				}
				writeSfcdLogLine(c.Out, line.Line)
			}
		}
		last = page
		if limit > 0 && printed >= limit {
			fmt.Fprintf(c.Err, "more lines; continue with --cursor %d\n", page.Next)
			break
		}
		q.After = page.Next
		if !page.More {
			if !follow {
				break
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(sfcdLogsPoll):
			}
		}
	}
	if format == cli.YAML {
		last.Lines = all
		return cli.Print(c.Out, cli.YAML, last, nil)
	}
	return nil
}

// writeSfcdLogLine prints one ring line as "time LEVEL sub msg k=v ...".
// A line that is not a JSON object is printed as it is.
func writeSfcdLogLine(w io.Writer, line string) {
	var rec map[string]any
	if json.Unmarshal([]byte(line), &rec) != nil {
		fmt.Fprintln(w, line)
		return
	}
	take := func(k string) string {
		v, ok := rec[k]
		delete(rec, k)
		if !ok {
			return ""
		}
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprint(v)
	}
	at, level, sub, msg := take("time"), take("level"), take("sub"), take("msg")
	if sub == "" {
		sub = "-"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %-5s %s %s", at, level, sub, msg)
	keys := make([]string, 0, len(rec))
	for k := range rec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := rec[k]
		var text string
		if s, ok := v.(string); ok {
			text = s
			if strings.ContainsAny(s, " \t\"=") || s == "" {
				text = strconv.Quote(s)
			}
		} else {
			raw, _ := json.Marshal(v)
			text = string(raw)
		}
		fmt.Fprintf(&b, " %s=%s", k, text)
	}
	fmt.Fprintln(w, b.String())
}
