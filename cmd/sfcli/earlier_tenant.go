// SPDX-License-Identifier: Apache-2.0

package main

import "github.com/jay94ks/seafield/internal/cli"

// tenantSince is when each tenant made under a used name was made. It only
// marks listed rows, so a server that does not answer gives no marks.
func (g *globals) tenantSince(c *cli.Context, s *session) map[string]int64 {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	since, err := s.Client.TenantSince(ctx, s.Target, s.Stored.Session)
	if err != nil {
		return nil
	}
	return since
}

// earlierMark marks a record (made at Unix seconds) of an earlier tenant of the
// name, which only a system administrator is shown.
func earlierMark(since map[string]int64, tenant string, at int64) string {
	if from := since[tenant]; from != 0 && at < from {
		return " (earlier tenant)"
	}
	return ""
}
