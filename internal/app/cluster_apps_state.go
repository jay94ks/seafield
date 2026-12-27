// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/network"
)

// clusterAppsState is the cluster app part of the Runtime (R18 S7): the
// owner of this node's cluster apps and what their reconcile pass keeps.
// Its zero value is ready; openClusterApps (cluster_apps.go) fills owner.
type clusterAppsState struct {
	owner *clusterapp.Owner
	dns   clusterAppDNS
	// stateDir is node.yaml's state_dir, the same before and after node
	// rotate-key: the app's data and the run directory of its management
	// socket (ListenManagement opens it there) live under it. Only the
	// container journal follows the current key's native namespace.
	stateDir string
	// images: cluster app -> loaded Engine image; reconcile pass only.
	images map[string]loadedClusterAppImage
	// problems: last reconcile problem per cluster app, for the host report.
	problems clusterAppProblems
	// webPort is node.yaml cluster_apps.web.port.
	webPort clusterAppPort
	// webDirect is the root-only Unix socket to sfc-web (webDirectSocket).
	webDirect clusterAppPort
	// daemon runs sfwd when node.yaml says run: daemon.
	daemon webDaemon
	// nat is network.SetClusterApps on a real server.
	nat func([]network.ClusterAppForward) error
	// resolver is cluster apps' DNS when their egress list has domains.
	resolver *clusterAppResolver
}
