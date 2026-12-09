// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// nodeFile is node.yaml as written (devel/design/yaml-formats.md 3.2).
// Node keeps the older Go fields; node and file translate between them.
type nodeFile struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name,omitempty"`
	// ID is the older key for name, still read (never written).
	ID string `yaml:"id,omitempty"`
	// Data is the state directory itself; the server identity is
	// data/identity and the default storage root its sibling data-storage.
	Data   string `yaml:"data"`
	Listen string `yaml:"listen"`
	// Bind is the address this server opens instead of listen (its
	// public endpoint); empty: listen.
	Bind   string `yaml:"bind,omitempty"`
	Socket string `yaml:"socket,omitempty"`
	// Dial false: never dial other nodes, only use sessions they open.
	Dial *bool `yaml:"dial,omitempty"`
	// Containers.Enabled turns on the network and workload modules.
	// Network is also on whenever ingress or cluster_apps.web is enabled.
	Containers  *NodeContainers    `yaml:"containers,omitempty"`
	Ingress     *IngressLocal      `yaml:"ingress,omitempty"`
	Engine      Engine             `yaml:"engine,omitempty"`
	Logs        Logs               `yaml:"logs,omitempty"`
	Diagnostics Diagnostics        `yaml:"diagnostics,omitempty"`
	Firewall    NodeFirewall       `yaml:"firewall,omitempty"`
	Shell       NodeShell          `yaml:"shell,omitempty"`
	ClusterApps ClusterApps        `yaml:"cluster_apps,omitempty"`
	Login       *CredentialBackend `yaml:"login,omitempty"`
	Vaults      []VaultBackend     `yaml:"vaults,omitempty"`
	Git         []GitCredential    `yaml:"git,omitempty"`
	CAs         []ServiceCA        `yaml:"cas,omitempty"`
}

// IdentityDirName is the server identity directory inside node.yaml data.
const IdentityDirName = "identity"

// node fills a Node from the file. It does not validate or resolve paths.
func (f nodeFile) node() (Node, error) {
	var c Node
	c.Version = f.Version
	if f.Name != "" && f.ID != "" {
		return c, errors.New("node.yaml has both name and id (the older key for name): keep name")
	}
	c.Node.Name, c.Node.StateDir, c.Node.Listen, c.Node.Bind, c.Node.ManagementSocket = nodeid.Name(f.Name+f.ID), f.Data, f.Listen, f.Bind, f.Socket
	if f.Data != "" {
		c.Node.IdentityDir = filepath.Join(f.Data, IdentityDirName)
	}
	c.Node.InboundOnly = f.Dial != nil && !*f.Dial
	ingress := IngressLocal{}
	if f.Ingress != nil {
		ingress = *f.Ingress
	}
	web := f.ClusterApps.Web != nil && f.ClusterApps.Web.Enabled
	if f.Containers != nil {
		c.Containers = *f.Containers
	}
	var body yaml.Node
	if err := body.Encode(ingress); err != nil {
		return c, errors.New("ingress must be a mapping")
	}
	c.Modules = map[string]Module{
		"network":  {Enabled: c.Containers.Enabled || ingress.Enabled || web},
		"workload": {Enabled: c.Containers.Enabled},
		"ingress":  {Enabled: ingress.Enabled, Body: body},
	}
	c.Engine, c.Logs, c.Diagnostics, c.Firewall, c.NodeShell, c.ClusterApps = f.Engine, f.Logs, f.Diagnostics, f.Firewall, f.Shell, f.ClusterApps
	c.Credentials, c.Vaults, c.GitCredentials, c.ServiceCAs = f.Login, f.Vaults, f.Git, f.CAs
	return c, nil
}

// file is the node.yaml shape of c. IdentityDir is not written: it is
// always data/identity.
func (c Node) file() (nodeFile, error) {
	f := nodeFile{Version: c.Version, Name: string(c.Node.Name), Data: c.Node.StateDir, Listen: c.Node.Listen, Bind: c.Node.Bind, Socket: c.Node.ManagementSocket}
	if cs := c.Containers; cs.Enabled || c.Modules["workload"].Enabled || len(cs.Root) > 0 {
		cs.Enabled = cs.Enabled || c.Modules["workload"].Enabled
		f.Containers = &cs
	}
	if c.Node.InboundOnly {
		no := false
		f.Dial = &no
	}
	if m, ok := c.Modules["ingress"]; ok && (m.Enabled || len(m.Body.Content) > 0) {
		var v IngressLocal
		if len(m.Body.Content) > 0 {
			if err := m.Decode(&v); err != nil {
				return f, err
			}
		}
		v.Enabled = m.Enabled
		f.Ingress = &v
	}
	f.Engine, f.Logs, f.Diagnostics, f.Firewall, f.Shell, f.ClusterApps = c.Engine, c.Logs, c.Diagnostics, c.Firewall, c.NodeShell, c.ClusterApps
	f.Login, f.Vaults, f.Git, f.CAs = c.Credentials, c.Vaults, c.GitCredentials, c.ServiceCAs
	return f, nil
}

// MarshalYAML writes c in the node.yaml shape.
func (c Node) MarshalYAML() (any, error) { return c.file() }

// UnmarshalYAML reads the node.yaml shape without LoadNode's checks.
func (c *Node) UnmarshalYAML(n *yaml.Node) error {
	var f nodeFile
	if err := n.Decode(&f); err != nil {
		return err
	}
	v, err := f.node()
	if err != nil {
		return err
	}
	*c = v
	return nil
}
