// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/storage"
)

// runDB is `sfcd db compact`: with sfcd stopped, copy control/fsm.db into a new
// file without its free pages and swap it in. sfcd does the same on start when
// the file is mostly free pages.
func runDB(args []string, file string, out, diagnostic io.Writer) int {
	if len(args) != 1 || args[0] != "compact" || file == "" {
		return fail(diagnostic, errors.New("usage: sfcd --config NODE.yaml db compact"), 2)
	}
	c, err := config.LoadNode(file)
	if err != nil {
		return fail(diagnostic, err, 2)
	}
	effective, _, err := bootstrap.Effective(c)
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	lock, err := storage.LockRoot(effective.Node.StateDir)
	if err != nil {
		return fail(diagnostic, fmt.Errorf("stop sfcd first: %w", err), 1)
	}
	defer lock.Close()
	r, err := storage.Compact(filepath.Join(effective.Node.StateDir, "control", "fsm.db"))
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	fmt.Fprintf(out, "fsm.db compacted: %d -> %d bytes, %d keys, took %s\n", r.Before, r.After, r.Keys, r.Took)
	return 0
}
