// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodearchive"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Standby is node.yaml standby: this sfcd waits beside another cluster's sfcd
// on the same server, so that the new cluster can be started, joined and filled
// from an export before the old one stops. A standby sfcd keeps to its own
// data folder, port and Raft. It holds off the engine, devices, ingress, the
// firewall, the web and the shell, and every job that writes outside this
// cluster (certificates, provider DNS, VPS, backups, builds, webhooks, the host
// memory slice, the node key line).
//
// standbyRuns names each background loop, member step, node job and worker with
// whether it runs in standby. A name that is not here fails
// TestStandbyTableNamesEveryBackgroundStart, so a new loop has to be decided
// when it is written. The decision is the reason in the comment on its line.
var standbyRuns = map[string]bool{
	// goLoop
	"loop:node-memory":         false, // writes the host's sfc-daemons.slice
	"loop:mesh-links":          true,  // this cluster's own links
	"loop:tombstone-purge":     true,  // this cluster's own Raft
	"loop:managed-events":      true,  // this cluster's own event log
	"loop:live-holds":          true,  // this cluster's own leases
	"loop:app-facts":           true,  // this cluster's own facts
	"loop:shared-volume-sweep": false, // removes volume folders on the server
	"loop:vps-traffic":         false, // calls the VPS provider
	"loop:vps":                 false, // creates and deletes VPS servers
	"loop:memory-profiles":     false, // reads and writes the engine's containers
	"loop:log-prune":           true,  // this node's own logs
	// member steps
	"member:identity-rotation":    true,  // this cluster's own keys
	"member:seal-key":             true,  // this cluster's own keys
	"member:node-jobs":            true,  // each job is decided below
	"member:registry-maintenance": false, // calls registries
	"member:compaction-skips":     true,  // this cluster's own Raft
	"member:builtin-vault":        true,  // this cluster's own vault
	"member:leader-members":       true,  // this cluster's own members
	// node jobs
	"job:image cache":       false, // pulls images into the engine
	"job:tunnel reconnects": false, // touches devices
	"job:compactions":       true,  // this cluster's own Raft
	// workers and listeners
	"worker:node-key":            false, // edits root's authorized_keys
	"worker:volume-backups":      false, // writes and prunes backups
	"worker:image-build":         false, // builds with the engine
	"worker:delivery-source":     false, // polls git and registries for deploys
	"worker:vpn":                 false, // sfvd and the VPN carrier
	"worker:engine-socket":       false, // /run/sfe/sfcd.sock is the old cluster's
	"worker:node-firewall":       false, // a firewall that is not managed removes SFC-INPUT, the old cluster's chain
	"worker:node-shell":          false, // the shell and its sudoers and keys
	"worker:managed-observation": false, // observes apps through the engine
	// module steps: only the ones that work on this cluster's own data run
	"step:clock-skew":                true,  // a process-wide time window read from this cluster
	"step:certificates":              true,  // this cluster's own certificate records
	"step:certificate-bodies":        true,  // this cluster's own certificate bodies
	"step:ingress-blocks":            false, // judges the ingress, which is off
	"step:checker-preparation":       false, // prepares checkers in the engine
	"step:route-gates":               false, // ingress routes
	"step:image-build-artifacts":     false, // engine images
	"step:image-build-drafts":        false, // files of builds
	"step:node-disks":                false, // formats, mounts and bundles this server's disks
	"step:node-firewall":             false, // writes nft rules
	"step:dns-upstream-log":          false, // writes the upstream DNS log of containers
	"step:root-containers":           false, // engine containers
	"step:node-storage":              false, // creates and registers a default storage root on this server
	"step:ingress-grants":            false, // ingress access
	"step:managed":                   false, // the whole managed pass: containers, networks, TUN, DNS
	"step:system-network":            false, // system devices
	"step:bridge-closures":           false, // bridges
	"step:network-leaves":            false, // networks
	"step:cluster-apps":              false, // cluster apps and the forward list in nftables
	"step:cluster-app-ingress":       false, // ingress of cluster apps
	"step:transit-policy":            false, // transit rules in the kernel
	"step:role-budget":               false, // transit budgets
	"step:cluster-images":            false, // images in the engine
	"step:registries":                false, // registries in the engine
	"step:registry-routes":           false, // ingress routes
	"step:ingress-tree":              false, // ingress
	"step:ingress-tree-auto":         false, // ingress
	"step:ingress-routable-advance":  false, // ingress
	"step:external-registry-readers": false, // registries
	"step:checker-cache":             false, // checker files
	"step:node-lifecycle":            false, // drains and leaves through the engine
	"step:tenant-retirements":        false, // removes tenants' containers and volumes
	// user requests that act on this server or outside it, refused in standby
	"request:node-disk":       false, // format, mount, bundle: the disks are the old cluster's
	"request:node-firewall":   false, // nft rules
	"request:node-shell":      false, // a shell on the server
	"request:volume-transfer": false, // reads volume files
}

// standbyNames lists the table's names, for the test and the start log.
func standbyNames() []string {
	names := make([]string, 0, len(standbyRuns))
	for n := range standbyRuns {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// holdsOff says whether this runtime is in standby and the named start is one
// it does not run. A name the table lacks is held off.
func (r *Runtime) holdsOff(name string) bool {
	return r.standby && !standbyRuns[name]
}

// standbyConfig is c as a standby sfcd uses it: every module and server-wide
// setting off, the rest as the file says. The file's own values are not
// changed, only the copy the runtime opens.
func standbyConfig(c config.Node) config.Node {
	off := make(map[string]config.Module, len(c.Modules))
	for name, m := range c.Modules {
		m.Enabled = false
		off[name] = m
	}
	c.Modules = off
	c.Containers.Enabled = false
	c.Firewall.Managed = false
	c.NodeShell = config.NodeShell{}
	c.ClusterApps = config.ClusterApps{}
	return c
}

// logStandby says once at start what standby holds off.
func (r *Runtime) logStandby() {
	var held []string
	for _, n := range standbyNames() {
		if !standbyRuns[n] {
			held = append(held, n)
		}
	}
	logsub.Infof(logsub.Members, "standby: this sfcd waits beside another cluster. Held off: the engine, devices, ingress, firewall, web and shell, and %s. Turn standby off in node.yaml and restart to use the final settings.", strings.Join(held, ", "))
}

// cutoverMarker is the node-local file that says the cutover is not closed.
// While it exists the sweeps that remove idle sfc devices and engine networks
// no journal of this sfcd names stay off: the old cluster's idle bridges and
// networks have exactly that shape.
func cutoverMarker(stateDir string) string { return filepath.Join(stateDir, nodearchive.CutoverMarker) }

// OpenCutover writes the marker ("open"). It is written whenever a standby sfcd
// starts, and again if it is missing; a marker that says "switched" stays.
func OpenCutover(stateDir string) error { return nodearchive.WriteCutoverOpen(stateDir) }

// SwitchCutover records, at the first start without standby, that the cluster
// is in service: the marker says "switched" from then on, and the standby reset
// never empties it.
func SwitchCutover(stateDir string) error { return nodearchive.SwitchCutover(stateDir) }

// CloseCutover removes the marker once the old cluster's networks, volumes and
// apps are adopted. It reports whether it was there.
func CloseCutover(stateDir string) (bool, error) {
	err := os.Remove(cutoverMarker(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// cutoverOpen says the cutover is not closed. Only a marker that is not there
// counts as closed: a marker that cannot be read is still open.
func cutoverOpen(stateDir string) bool {
	_, err := os.Stat(cutoverMarker(stateDir))
	return !errors.Is(err, fs.ErrNotExist)
}

// refuseInStandby refuses a user request that would act on this server or
// outside it while this sfcd waits beside another cluster, with the reason
// logged once.
func (r *Runtime) refuseInStandby(name string) error {
	if !r.holdsOff("request:" + name) {
		return nil
	}
	logsub.Changed(logsub.Members, "standby/request/"+name, "standby: refused the %s request: this node waits beside another cluster and does nothing on this server until standby is turned off", name)
	return fmt.Errorf("%w: this node is in standby", sfcp.ErrAdmission)
}
