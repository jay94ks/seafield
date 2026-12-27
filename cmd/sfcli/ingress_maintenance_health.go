// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/userauth"
)

// check refuses a target that no node has or that answers as unhealthy, and
// warns about the rest.
func checkStandIn(c *cli.Context, h userauth.StandIn, target tree.Target, force bool) error {
	line := fmt.Sprintf("{node: NODE, gateway: none, service: %s, port: %d}", target.Service, target.Port)
	if len(h.Nodes) != 0 && len(h.Missing) == len(h.Nodes) {
		return fmt.Errorf("no node that serves the app has an instance of %s: add %s to its app.yaml with node %s", ingressTargetText(target), line, strings.Join(h.Nodes, " or "))
	}
	if len(h.Missing) != 0 {
		fmt.Fprintf(c.Err, "warning: %s has no instance on %s: add %s with that node\n", ingressTargetText(target), strings.Join(h.Missing, ", "), line)
	}
	if len(h.Unhealthy) != 0 {
		if !force {
			return fmt.Errorf("%s has no healthy backend on %s (--force turns maintenance on anyway)", ingressTargetText(target), strings.Join(h.Unhealthy, ", "))
		}
		fmt.Fprintf(c.Err, "warning: %s has no healthy backend on %s\n", ingressTargetText(target), strings.Join(h.Unhealthy, ", "))
	}
	if len(h.Unknown) != 0 {
		fmt.Fprintf(c.Err, "warning: the state of %s on %s is unknown\n", ingressTargetText(target), strings.Join(h.Unknown, ", "))
	}
	return nil
}
