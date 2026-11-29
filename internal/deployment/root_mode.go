// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"

	"github.com/jay94ks/seafield/internal/workload"
)

// RootMode: the service asked to run as root (user: "0:0" or root;
// devel/design/root-containers.md). It runs only where the server's
// node.yaml allows its tenant and a system administrator granted it.
func (s ComposeService) RootMode() bool { return s.User == workload.RootUser }

// capDrop is the one cap_drop a service may have: ALL, or in root mode the
// two capabilities taken out of the engine's default set.
func (s ComposeService) capDrop() []string {
	if s.RootMode() {
		return slices.Clone(workload.RootCapDrop)
	}
	return []string{"ALL"}
}

// securityOpt: no-new-privileges, except in root mode where sudo must work.
func (s ComposeService) securityOpt() []string {
	if s.RootMode() {
		return nil
	}
	return []string{"no-new-privileges:true"}
}

// RootServices lists the services of c that ask for root mode, sorted.
func (c Compose) RootServices() []string {
	var names []string
	for name, s := range c.Services {
		if s.RootMode() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
