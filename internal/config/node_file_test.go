// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The node.yaml of devel/design/yaml-formats.md 3.2 loads into the Node
// fields, and MarshalYAML writes the same flat shape back.
func TestNodeFileFlatShapeRoundTrips(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "node.yaml")
	text := `version: 1
id: node-a
data: /var/lib/sfc
listen: 192.0.2.10:7443
socket: /run/sfcdp.sock
dial: false
containers:
  enabled: true
  root: [build]
ingress:
  enabled: true
  gateways:
    local: {enabled: true, addresses: [192.0.2.10], ports: [8443], sources: [10.0.0.0/8], listeners: [{id: lan, address: "192.0.2.10:8443", tls: true}]}
engine:
  build: false
  logs: {quiet: 200ms, wait: 5s, size: 16MiB}
logs: {limit: 5%, keep: 7d}
firewall:
  enabled: true
  open: [tcp/22 from 192.168.1.0/24]
shell: {ssh: 127.0.0.1:2222, hostkey: /etc/ssh/ssh_host_ed25519_key.pub}
cluster_apps:
  web: {enabled: true, seal: /etc/sfc/web-seal.key, uid: 10001, port: 8080}
login: {profile: system, address: https://vault.test:8200, mount: kv, ca: /etc/sfc/vault-ca.pem, token_file: /etc/sfc/vault.token}
vaults: [{realm: tenant, profile: values, address: https://vault.test:8200, mount: kv, prefix: tenant, ca: /etc/sfc/vault-ca.pem, token_file: /etc/sfc/vault.token, values: true}]
git: [{tenant: default, profile: git-read, repository: https://git.test/team/app.git, username: reader, password_file: /etc/sfc/git.token, ca: /etc/sfc/git-ca.pem}]
cas: [{tenant: default, ca: /etc/sfc/service-ca.pem}]
`
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadNode(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Node.Name != "node-a" || c.Node.ID != "" || c.Node.StateDir != "/var/lib/sfc" || c.Node.IdentityDir != "/var/lib/sfc/identity" || c.Node.ManagementSocket != "/run/sfcdp.sock" || !c.Node.InboundOnly {
		t.Fatal("node", c.Node)
	}
	if !c.Modules["network"].Enabled || !c.Modules["workload"].Enabled || !c.Modules["ingress"].Enabled {
		t.Fatal("modules", c.Modules)
	}
	if !c.Containers.RootAllowed("build") || c.Containers.RootAllowed("shop") || c.Containers.RootAllowed("") {
		t.Fatal("containers.root", c.Containers)
	}
	var local IngressLocal
	if err = c.Modules["ingress"].Decode(&local); err != nil || len(local.Gateways.Local.AllowedSources) != 1 {
		t.Fatal("gateway sources", local, err)
	}
	if c.Engine.BuildEnabled() || c.Engine.Logs.NotifyQuiet != "200ms" || c.Engine.Logs.MaxSize != "16MiB" || !c.Firewall.Managed || c.NodeShell.SSHEndpoint != "127.0.0.1:2222" || c.ClusterApps.Web.SealKeyFile != "/etc/sfc/web-seal.key" {
		t.Fatal("sections", c.Engine, c.Firewall, c.NodeShell, c.ClusterApps.Web)
	}
	if c.Credentials.CAFile != "/etc/sfc/vault-ca.pem" || c.Vaults[0].CAFile != "/etc/sfc/vault-ca.pem" || c.GitCredentials[0].CAFile != "/etc/sfc/git-ca.pem" || c.ServiceCAs[0].CAFile != "/etc/sfc/service-ca.pem" {
		t.Fatal("ca paths", c.Credentials, c.Vaults, c.GitCredentials, c.ServiceCAs)
	}
	out, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"state_dir", "identity_dir", "modules", "node:", "ca_file", "allowed_sources", "seal_key_file", "keep_open", "notify_quiet"} {
		if strings.Contains(string(out), old) {
			t.Fatalf("marshal wrote old key %s:\n%s", old, out)
		}
	}
	if err = os.WriteFile(path, out, 0600); err != nil {
		t.Fatal(err)
	}
	again, err := LoadNode(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !reflect.DeepEqual(again.Node, c.Node) || again.Modules["ingress"].Enabled != c.Modules["ingress"].Enabled || !reflect.DeepEqual(again.ClusterApps, c.ClusterApps) || !reflect.DeepEqual(again.Vaults, c.Vaults) || !reflect.DeepEqual(again.Firewall, c.Firewall) || !reflect.DeepEqual(again.Containers, c.Containers) {
		t.Fatalf("round trip changed the node:\n%s", out)
	}
}

// engine.logs.size takes a Y3 size, not the older k/m/g.
func TestEngineLogSizeIsAY3Size(t *testing.T) {
	for size, want := range map[string]int64{"": 64 << 20, "64MiB": 64 << 20, "1GiB": 1 << 30, "262144": 256 << 10} {
		if n, err := (EngineLogs{MaxSize: size}).MaxSizeBytes(); err != nil || n != want {
			t.Error(size, n, err)
		}
	}
	for _, bad := range []string{"64m", "64MB", "1g", "64 MiB"} {
		if _, err := (EngineLogs{MaxSize: bad}).MaxSizeBytes(); err == nil {
			t.Error(bad, "accepted")
		}
	}
}

// containers.root: "*" allows every tenant; no list, or no block, allows
// none (devel/design/root-containers.md).
func TestContainersRootAllowsOnlyListedTenants(t *testing.T) {
	if !(NodeContainers{Enabled: true, Root: []string{RootAll}}).RootAllowed("any") {
		t.Fatal(`"*" refused a tenant`)
	}
	for _, c := range []NodeContainers{{}, {Enabled: true}, {Enabled: true, Root: []string{}}} {
		if c.RootAllowed("build") {
			t.Fatal("root allowed without containers.root", c)
		}
	}
}

// A node.yaml in the pre-0.1.0 shape is refused with the keys it uses and
// what replaced them.
func TestOlderNodeKeysAreNamedInTheRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.yaml")
	text := `version: 1
node:
  id: node-a
  state_dir: /var/lib/sfc
  listen: 192.0.2.10:7443
cluster_apps:
  web: {enabled: true, seal_key_file: /etc/sfc/web-seal.key}
`
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadNode(path)
	if err == nil {
		t.Fatal("older shape accepted")
	}
	for _, want := range []string{"node →", "state_dir → data", "seal_key_file → seal", "node.managed.example.yaml"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal does not name %q: %v", want, err)
		}
	}
	// A refusal without older keys stays as it was.
	if err := os.WriteFile(path, []byte("version: 1\nname: node-a\nunknown_key: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNode(path); err == nil || strings.Contains(err.Error(), "before 0.1.0") {
		t.Fatal("plain refusal", err)
	}
}

func TestNodeFileStandbyRoundTripsAndIsOffByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.yaml")
	write := func(extra string) Node {
		t.Helper()
		if err := os.WriteFile(path, []byte("version: 1\nname: node-a\ndata: /var/lib/sfc-new\nlisten: 192.0.2.10:7444\n"+extra), 0600); err != nil {
			t.Fatal(err)
		}
		c, err := LoadNode(path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if write("").Standby {
		t.Fatal("standby is on without being asked")
	}
	c := write("standby: true\ncontainers: {enabled: true}\n")
	if !c.Standby || !c.Containers.Enabled || !c.Modules["workload"].Enabled {
		t.Fatalf("standby keeps the file's final settings: %+v", c)
	}
	out, err := yaml.Marshal(c)
	if err != nil || !strings.Contains(string(out), "standby: true") {
		t.Fatalf("written file lost standby: %s, %v", out, err)
	}
	off, _ := yaml.Marshal(write(""))
	if strings.Contains(string(off), "standby") {
		t.Fatalf("an off standby is written: %s", off)
	}
}
