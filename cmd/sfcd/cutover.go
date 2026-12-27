// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/jay94ks/seafield/internal/app"
	"github.com/jay94ks/seafield/internal/config"
)

// runCutover is `sfcd cutover close`: it removes this node's cutover marker.
// A sfcd that started in standby writes the marker, and while it is there the
// sweep of idle sfc devices and engine networks stays off, because the old
// cluster's idle bridges and networks look exactly like what the sweep
// removes. Close it after the old cluster's networks, volumes and apps are
// adopted; the next managed pass then sweeps what no journal names.
func runCutover(args []string, file string, out, diagnostic io.Writer) int {
	if len(args) != 1 || args[0] != "close" || file == "" {
		return fail(diagnostic, errors.New("usage: sfcd --config FILE cutover close"), 2)
	}
	c, err := config.LoadNode(file)
	if err != nil {
		return fail(diagnostic, err, 2)
	}
	if c.Standby {
		return fail(diagnostic, errors.New("standby is still on in node.yaml: turn it off and restart sfcd before closing the cutover"), 1)
	}
	was, err := app.CloseCutover(c.Node.StateDir)
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	if !was {
		fmt.Fprintln(out, "the cutover was not open on this node")
		return 0
	}
	fmt.Fprintln(out, "the cutover is closed: the next managed pass sweeps idle sfc devices and engine networks that no journal of this node names")
	return 0
}
