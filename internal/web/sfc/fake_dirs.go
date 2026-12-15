// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/nodedirs"
)

// FixtureDir is a directory of a server in the fake world; its parents exist
// too.
type FixtureDir struct {
	Node string
	Path string
}

func (c *fakeConn) NodeDirs(ctx context.Context, node, p, after string) (NodeDirsPage, error) {
	const m = "node-dirs"
	if err := c.adminOnly(ctx, m); err != nil {
		return NodeDirsPage{}, err
	}
	defer c.unlock()
	if !nodedirs.Valid(p) || nodedirs.Hidden(p, nil) || strings.ContainsAny(after, "/\x00") {
		return NodeDirsPage{}, fail(m, CodeInvalid, "")
	}
	known, found := false, false
	names := map[string]bool{}
	for _, d := range c.f.w.dirs {
		if d.Node != node {
			continue
		}
		known = true
		if d.Path == p || strings.HasPrefix(d.Path, strings.TrimSuffix(p, "/")+"/") {
			found = true
		}
		if rest, ok := strings.CutPrefix(d.Path, strings.TrimSuffix(p, "/")+"/"); ok && rest != "" {
			names[strings.SplitN(rest, "/", 2)[0]] = true
		}
	}
	if !known {
		return NodeDirsPage{}, fail(m, CodeUnavailable, "")
	}
	if !found && p != "/" {
		return NodeDirsPage{}, fail(m, CodeMissing, "")
	}
	all := make([]string, 0, len(names))
	for n := range names {
		all = append(all, n)
	}
	sort.Strings(all)
	var page NodeDirsPage
	for _, n := range all {
		if after != "" && n <= after {
			continue
		}
		if len(page.Dirs) == nodedirs.PageSize {
			page.Next = page.Dirs[len(page.Dirs)-1].Name
			break
		}
		page.Dirs = append(page.Dirs, nodedirs.Entry{Name: n, Mounted: false})
	}
	return page, nil
}
