// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"slices"
	"strconv"

	"gopkg.in/yaml.v3"
)

// NodeContainers is node.yaml containers (devel/design/yaml-formats.md
// 3.2, devel/design/root-containers.md). Without the block containers are
// off and root mode is off.
type NodeContainers struct {
	// Enabled turns on the network and workload modules.
	Enabled bool `yaml:"enabled,omitempty" json:",omitempty"`
	// Root lists the tenants whose containers may run in root mode on this
	// server, or "*" for all. Empty: no root mode on this server, whatever
	// the cluster grants. Only the server's own file sets it.
	Root []string `yaml:"root,omitempty" json:",omitempty"`
}

// RootAll in containers.root allows root mode for every tenant.
const RootAll = "*"

// UnmarshalYAML refuses the old bool form so it is not read as "off".
func (c *NodeContainers) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return errors.New("invalid field containers: write containers.enabled (containers is a block)")
	}
	type plain NodeContainers
	return n.Decode((*plain)(c))
}

// Validate checks the block: root needs enabled, "*" stands alone, no
// name twice. A tenant name the cluster does not have is not an error
// here; node.yaml alone cannot know it.
func (c NodeContainers) Validate() error {
	if !c.Enabled && len(c.Root) > 0 {
		return errors.New("invalid field containers: root needs containers.enabled: true")
	}
	seen := map[string]bool{}
	for _, t := range c.Root {
		if t == RootAll && len(c.Root) > 1 {
			return errors.New(`invalid field containers.root: "*" cannot be listed with tenant names`)
		}
		if t == "" || t != RootAll && !tenantName(t) {
			return errors.New("invalid field containers.root: " + strconv.Quote(t) + " is not a tenant name")
		}
		if seen[t] {
			return errors.New("invalid field containers.root: " + strconv.Quote(t) + " is listed twice")
		}
		seen[t] = true
	}
	return nil
}

// RootAllowed reports whether this server's node.yaml lets tenant run a
// root-mode container. It is the last word: no cluster grant widens it.
func (c NodeContainers) RootAllowed(tenant string) bool {
	if tenant == "" {
		return false
	}
	return slices.Contains(c.Root, RootAll) || slices.Contains(c.Root, tenant)
}

func tenantName(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i, ch := range []byte(s) {
		if !(ch >= 'a' && ch <= 'z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '-')) {
			return false
		}
	}
	return true
}
