// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"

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
	// Standby: wait beside another cluster's sfcd on this server (Node.Standby).
	Standby bool `yaml:"standby,omitempty"`
	// Dial false: never dial other nodes, only use sessions they open.
	Dial *bool `yaml:"dial,omitempty"`
	// Containers.Enabled turns on the network and workload modules.
	// Network is also on whenever ingress or cluster_apps.web is enabled.
	Containers  *NodeContainers    `yaml:"containers,omitempty"`
	Ingress     *IngressLocal      `yaml:"ingress,omitempty"`
	Engine      Engine             `yaml:"engine,omitempty"`
	Logs        Logs               `yaml:"logs,omitempty"`
	Memory      Memory             `yaml:"memory,omitempty"`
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
	c.Standby = f.Standby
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
	c.Engine, c.Logs, c.Memory, c.Diagnostics, c.Firewall, c.NodeShell, c.ClusterApps = f.Engine, f.Logs, f.Memory, f.Diagnostics, f.Firewall, f.Shell, f.ClusterApps
	c.Credentials, c.Vaults, c.GitCredentials, c.ServiceCAs = f.Login, f.Vaults, f.Git, f.CAs
	return c, nil
}

// file is the node.yaml shape of c. IdentityDir is not written: it is
// always data/identity.
func (c Node) file() (nodeFile, error) {
	f := nodeFile{Version: c.Version, Name: string(c.Node.Name), Data: c.Node.StateDir, Listen: c.Node.Listen, Bind: c.Node.Bind, Socket: c.Node.ManagementSocket, Standby: c.Standby}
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
	f.Engine, f.Logs, f.Memory, f.Diagnostics, f.Firewall, f.Shell, f.ClusterApps = c.Engine, c.Logs, c.Memory, c.Diagnostics, c.Firewall, c.NodeShell, c.ClusterApps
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

// olderNodeKeys are node.yaml keys from before the flat 0.1.0 shape
// (devel/design/yaml-formats.md 3.2) with what replaced them. 0.1.0 does not
// read them; a refusal that meets one says what to write instead.
var olderNodeKeys = map[string]string{
	"node":              "its keys go at the top level (name, data, listen, socket, dial)",
	"modules":           "each module is its own top-level section (containers, ingress)",
	"state_dir":         "data",
	"identity_dir":      "nothing: the identity is data/identity",
	"management_socket": "socket",
	"inbound_only":      "dial: false",
	"credentials":       "login",
	"service_cas":       "cas",
	"git_credentials":   "git",
	"node_shell":        "shell",
	"ssh_endpoint":      "ssh",
	"host_public_key":   "hostkey",
	"seal_key_file":     "seal",
	"ca_file":           "ca",
	"allowed_sources":   "sources",
	"keep_open":         "open",
	"managed":           "enabled",
	"notify_quiet":      "quiet",
}

// withOlderNodeKeys adds to a node.yaml refusal the older keys the file
// uses and their 0.1.0 names. It reads only key names; err stays the cause.
func withOlderNodeKeys(path string, err error) error {
	b, readErr := os.ReadFile(path)
	if readErr != nil {
		return err
	}
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil {
		return err
	}
	found := map[string]bool{}
	var walk func(n *yaml.Node, depth int)
	walk = func(n *yaml.Node, depth int) {
		if n == nil || depth > 32 {
			return
		}
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				if _, ok := olderNodeKeys[n.Content[i].Value]; ok {
					found[n.Content[i].Value] = true
				}
			}
		}
		for _, c := range n.Content {
			walk(c, depth+1)
		}
	}
	walk(&doc, 0)
	if len(found) == 0 {
		return err
	}
	var hints []string
	for _, key := range slices.Sorted(maps.Keys(found)) {
		hints = append(hints, key+" → "+olderNodeKeys[key])
	}
	return fmt.Errorf("%w (node.yaml uses keys from before 0.1.0: %s; see node.managed.example.yaml in /usr/share/doc/sfcd/examples)", err, strings.Join(hints, "; "))
}
