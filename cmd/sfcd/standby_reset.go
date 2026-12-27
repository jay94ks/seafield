// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/nodearchive"
)

// runStandby is `sfcd --config NEW.yaml standby reset --unit UNIT`: it empties
// the standby cluster's state on this node, so that a last bundle that was
// refused (or a bundle changed in a way the second import does not carry over)
// can be imported again from the start as a first import. See
// nodearchive.ResetStandby for what it moves and when it refuses. The node file
// has to be the standby's own and say `standby: true`; the old cluster's node
// file and state are never named.
func runStandby(args []string, file string, out, diagnostic io.Writer) int {
	if len(args) == 0 || args[0] != "reset" || file == "" {
		return fail(diagnostic, errors.New("usage: sfcd --config NEW.yaml standby reset --unit UNIT"), 2)
	}
	fs := flag.NewFlagSet("standby reset", flag.ContinueOnError)
	fs.SetOutput(diagnostic)
	unit := fs.String("unit", "", "the standby's systemd unit (stopped first)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *unit == "" {
		return fail(diagnostic, errors.New("usage: sfcd --config NEW.yaml standby reset --unit UNIT"), 2)
	}
	c, err := config.LoadNode(file)
	if err != nil {
		return fail(diagnostic, err, 2)
	}
	if !c.Standby {
		return fail(diagnostic, errors.New("standby reset: this node file does not say standby: true; a live cluster is never emptied here"), 1)
	}
	aside, err := nodearchive.ResetStandby(nodearchive.ResetOptions{Host: systemHost{}, StateDir: c.Node.StateDir, Unit: *unit})
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	fmt.Fprintf(out, "the standby's state was moved to %s and %s is empty; start %s, initialise and join the standby cluster again, then import the whole export as a first import. The old cluster was not touched\n", aside, c.Node.StateDir, *unit)
	return 0
}
