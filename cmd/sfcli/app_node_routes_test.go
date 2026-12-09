// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

const webRoutes = `name: cluster-app/web
x-sfc:
  ingress:
  - node: node-a
    host: sfc.example.com
`

// cluster-app/NAME routes are ingress tree slots now: app diff, deploy and
// down refuse the file and the name as a usage error.
func TestAppCommandsRefuseClusterAppRoutes(t *testing.T) {
	n := newGroup9Node(t)
	file := n.file("web.yaml", webRoutes)
	n.run(2, "app", "diff", "-f", file)
	n.run(2, "app", "deploy", "-f", file)
	n.run(2, "app", "down", "cluster-app/web")
}
