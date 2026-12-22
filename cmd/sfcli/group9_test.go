// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// group9Node is a managed node with one tenant and a logged-in session that
// the commands use instead of the wallet.
type group9Node struct {
	t    *testing.T
	m    *managedNode
	s    *session
	root string
}

func newGroup9Node(t *testing.T) *group9Node {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	admin, err := identity.Create(filepath.Join(root, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(admin.Private) })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	m := newManagedNode(t, ctx, root, "node-a", admin)
	m.EnrollAdmin(access.User{ID: "sys", Username: "operator", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: admin.Public, Enabled: true}}})
	if r := m.Change("tenant", "create-tenant", 0, control.TenantID{ID: "shop"}); r.Code != state.Applied {
		t.Fatal("create tenant", r)
	}
	// A secret (a certificate key) is handed to the voters only once each has
	// published its seal key, which a node does a moment after it starts and
	// asks again while no app leader is current; under load an import sent
	// before that never completes. Wait for it, as a real operator's first
	// import would not run in the first second.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		view, err := m.Runtime.Engine().Read(ctx, false)
		if err == nil {
			if _, ok := m.Policy.NodeSealKey(view.State, m.Runtime.Identity.Public); ok {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the node's seal key was not published")
		}
	}
	return &group9Node{t: t, m: m, s: managedSession(t, m, home), root: root}
}

// run executes one command line and returns its output; want is the exit
// code.
func (n *group9Node) run(want int, args ...string) string {
	n.t.Helper()
	var out, why bytes.Buffer
	g := &globals{session: n.s}
	code := cli.Execute(newRoot(g), append([]string{"-y", "--tenant", "shop"}, args...), cli.Env{Context: n.m.ctx, In: strings.NewReader(""), Out: &out, Err: &why})
	if code != want {
		n.t.Fatalf("%v: exit %d, want %d\n%s%s", args, code, want, out.String(), why.String())
	}
	return out.String()
}

// runBoth is run that also returns what sfcli wrote to stderr.
func (n *group9Node) runBoth(want int, args ...string) (string, string) {
	n.t.Helper()
	var out, why bytes.Buffer
	g := &globals{session: n.s}
	code := cli.Execute(newRoot(g), append([]string{"-y", "--tenant", "shop"}, args...), cli.Env{Context: n.m.ctx, In: strings.NewReader(""), Out: &out, Err: &why})
	if code != want {
		n.t.Fatalf("%v: exit %d, want %d\n%s%s", args, code, want, out.String(), why.String())
	}
	return out.String(), why.String()
}

func (n *group9Node) file(name, text string) string {
	n.t.Helper()
	path := filepath.Join(n.root, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		n.t.Fatal(err)
	}
	return path
}

func (n *group9Node) opState(id string) cli.Op {
	n.t.Helper()
	x, err := openOps()
	if err != nil {
		n.t.Fatal(err)
	}
	defer x.Close()
	op, err := x.Get(id)
	if err != nil {
		n.t.Fatal(err)
	}
	return op
}

func TestLifecycleCommands(t *testing.T) {
	n := newGroup9Node(t)
	tenant, _ := n.m.Catalog().Tenant("shop")
	if r := n.m.Change("nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{"node-a"})); r.Code != state.Applied {
		t.Fatal("assign nodes", r)
	}

	policy := n.file("lifecycle-policy.yaml", `version: 1
enabled: true
source: 256KiB
execution:
  concurrency: 1
  timeout: 5s
  memory: 32MiB
  output: 4KiB
  probe: 4KiB
  capabilities: [file]
`)
	n.run(0, "lifecycle", "policy", "set", "-f", policy, "--id", "policy-1")
	if op := n.opState("policy-1"); op.State != cli.Done {
		t.Fatalf("policy op: %+v", op)
	}
	shown := n.run(0, "lifecycle", "policy", "show")
	if !strings.Contains(shown, "version: 1") || !strings.Contains(shown, "source: 256KiB") || !strings.Contains(shown, "memory: 32MiB") {
		t.Fatal("policy show:\n" + shown)
	}
	// What show prints can be set again unchanged.
	n.run(0, "lifecycle", "policy", "set", "-f", n.file("again.yaml", shown))

	source := n.file("ready.js", "// first\nexport default async function check(req, probe) {\n  return { status: \"pass\", reason: \"ready\" };\n}\n")
	put := []string{"lifecycle", "script", "put", "ready", "-f", source, "--id", "put-1"}
	n.run(0, put...)
	if op := n.opState("put-1"); op.State != cli.Done || op.Kind != "lifecycle-script" {
		t.Fatalf("put op: %+v", op)
	}
	view, err := n.m.Runtime.Engine().Read(n.m.ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	before := view.State.Index()
	// The same ID continues the saved put; the files are not read again and
	// nothing is proposed again.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	n.run(0, put...)
	if view, err = n.m.Runtime.Engine().Read(n.m.ctx, true); err != nil || view.State.Index() != before {
		t.Fatal("repeated put proposed again", err)
	}

	list := n.run(0, "lifecycle", "script", "list")
	if !strings.Contains(list, "ready") {
		t.Fatal("script list:\n" + list)
	}
	if out := n.run(0, "lifecycle", "script", "show", "ready", "--source"); !strings.Contains(out, "// first") {
		t.Fatal("script show --source:\n" + out)
	}
	n.run(0, "op", "show", "put-1")
	n.run(2, "lifecycle", "script", "retire", "ready")
	n.run(0, "lifecycle", "script", "retire", "ready", "--revision", "1")
	n.run(0, "lifecycle", "script", "delete", "ready", "--revision", "1")
	if out := n.run(0, "lifecycle", "script", "list"); !strings.Contains(out, "deleted") {
		t.Fatal("deleted revision not shown as deleted:\n" + out)
	}
}

func TestIngressBlockCommands(t *testing.T) {
	n := newGroup9Node(t)
	// Tenant hosts come from domains now (sfcli domain); the old grant
	// command is gone.
	n.run(2, "ingress", "hosts", "show")
	n.run(2, "ingress", "block", "b1", "--scope", "route")
	n.run(0, "--reason", "maintenance", "ingress", "block", "b1", "--scope", "tenant", "--for", "1h")
	if out := n.run(0, "ingress", "blocks"); !strings.Contains(out, "b1") {
		t.Fatal("blocks:\n" + out)
	}
	n.run(0, "ingress", "extend", "b1", "--for", "2h")
	n.run(0, "ingress", "unblock", "b1")
	if out := n.run(0, "ingress", "blocks"); !strings.Contains(out, "removed") {
		t.Fatal("unblocked block not shown as removed:\n" + out)
	}
}

func TestCertificateCommands(t *testing.T) {
	n := newGroup9Node(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "shop.example.com"}, DNSNames: []string{"shop.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	chain := n.file("chain.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	keyFile := n.file("key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey})))

	n.run(2, "certificate", "import", "shop", "--chain", chain, "--key", keyFile)
	n.run(0, "--tenant", "", "ingress", "domain", "add", "example.com")
	n.run(0, "certificate", "import", "--chain", chain, "--key", keyFile, "--id", "cert-1")
	if op := n.opState("cert-1"); op.State != cli.Done || op.Kind != "certificate-put" || strings.Contains(op.Summary, "PRIVATE") {
		t.Fatalf("certificate op: %+v", op)
	}
	// The key is not read again for the same ID.
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	n.run(0, "certificate", "import", "--chain", chain, "--key", keyFile, "--id", "cert-1")
	// The first body is made by the module step after the record is committed;
	// until then the list shows the record alone.
	for i := 0; i < 100 && !strings.Contains(n.run(0, "certificate", "list"), "linked"); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	// A second upload of the same chain is reported, not sent.
	if out := n.run(0, "certificate", "import", "--chain", chain, "--key", keyFile); !strings.Contains(out, "linked") {
		t.Fatal("existing certificate not reported:\n" + out)
	}
	sum := sha256.Sum256(der)
	id := hex.EncodeToString(sum[:])
	if out := n.run(0, "certificate", "list"); !strings.Contains(out, id[:12]) || !strings.Contains(out, "linked") {
		t.Fatal("certificate list:\n" + out)
	}
	if out := n.run(0, "certificate", "list", "--unlinked"); strings.Contains(out, id[:12]) {
		t.Fatal("linked certificate listed as unlinked:\n" + out)
	}
	for _, arg := range []string{"shop.example.com", id[:12], id} {
		if out := n.run(0, "certificate", "show", arg); !strings.Contains(out, id) || !strings.Contains(out, "CN=shop.example.com") {
			t.Fatal("certificate show " + arg + ":\n" + out)
		}
	}
	if out := n.run(0, "certificate", "show", "--issuer", "shop.example.com", "--serial", "1"); !strings.Contains(out, id) {
		t.Fatal("certificate show by issuer and serial:\n" + out)
	}
	if _, diag := n.runBoth(1, "certificate", "delete", id[:12]); !strings.Contains(diag, "--unlink") {
		t.Fatal("linked delete names --unlink:\n" + diag)
	}
	n.run(0, "certificate", "disable", id[:12])
	if out := n.run(0, "certificate", "list", "--pending"); !strings.Contains(out, "disabled") {
		t.Fatal("disabled certificate not pending destroy:\n" + out)
	}
	n.run(0, "certificate", "delete", id[:12])
}

func TestDomainCommands(t *testing.T) {
	n := newGroup9Node(t)
	// Domains are ingress tree points: sfcli ingress domain adds them,
	// sfcli domain reads them.
	n.run(2, "domain", "add", "shop.example.com")
	n.run(0, "--tenant", "", "ingress", "domain", "add", "shop.example.com")
	n.run(0, "--tenant", "", "ingress", "domain", "add", "shop.example.org", "--owner", "shop")
	out := n.run(0, "--tenant", "", "domain", "list")
	if !strings.Contains(out, "shop.example.com") || !strings.Contains(out, "(cluster)") || !strings.Contains(out, "shop.example.org") {
		t.Fatal("domain list:\n" + out)
	}
	if out = n.run(0, "domain", "list", "-o", "json"); strings.Contains(out, "shop.example.com") || !strings.Contains(out, "shop.example.org") {
		t.Fatal("tenant domain list:\n" + out)
	}
	n.run(0, "--tenant", "", "ingress", "domain", "remove", "shop.example.com")
	if out = n.run(0, "--tenant", "", "domain", "list", "-o", "json"); strings.Contains(out, "shop.example.com") {
		t.Fatal("domain list after remove:\n" + out)
	}
	n.run(2, "domain", "requests", "approve", "shop", "www.example.net")
	if out = n.run(0, "--tenant", "", "domain", "requests", "list", "-o", "json"); strings.TrimSpace(out) != "[]" {
		t.Fatal("requests list:\n" + out)
	}
	n.run(2, "--tenant", "", "domain", "certificates")
	if out = n.run(0, "domain", "certificates", "-o", "json"); strings.TrimSpace(out) != "[]" {
		t.Fatal("tenant certificates:\n" + out)
	}
}

func TestLifecyclePolicyFileRoundTrip(t *testing.T) {
	p := checker.TenantPolicy{Tenant: "shop", Enabled: true, SourceBytes: 256 << 10,
		Execution: checker.ExecutionPolicy{MaxConcurrent: 1, TimeoutMS: 5000, MemoryBytes: 48 << 20, OutputBytes: 4096, ProbeBytes: 4096, Capabilities: []string{"file"}}}
	var out bytes.Buffer
	if err := writeLifecyclePolicy(&out, p); err != nil {
		t.Fatal(err)
	}
	var f lifecyclePolicyFile
	d := yaml.NewDecoder(bytes.NewReader(out.Bytes()))
	d.KnownFields(true)
	if err := d.Decode(&f); err != nil {
		t.Fatal(err, out.String())
	}
	back, err := f.policy("shop")
	if err != nil {
		t.Fatal(err, out.String())
	}
	if back.Execution.MemoryBytes != p.Execution.MemoryBytes || back.Execution.TimeoutMS != 5000 || back.SourceBytes != p.SourceBytes {
		t.Fatalf("round trip changed the policy: %+v", back)
	}
	f.Version = 2
	if _, err = f.policy("shop"); err == nil {
		t.Fatal("version 2 accepted")
	}
	f.Version, f.Execution.Timeout = 1, "soon"
	if _, err = f.policy("shop"); err == nil || !strings.Contains(err.Error(), "execution.timeout") {
		t.Fatal("bad time accepted", err)
	}
	// timeout and memory default to 30s and 32MiB; modules is reserved.
	f.Execution.Timeout, f.Execution.Memory = "", ""
	if back, err = f.policy("shop"); err != nil || back.Execution.TimeoutMS != checker.DefaultTimeoutMS || back.Execution.MemoryBytes != checker.DefaultMemoryBytes {
		t.Fatal("defaults", back.Execution, err)
	}
	var modules lifecyclePolicyFile
	if err = yaml.Unmarshal([]byte("version: 1\nenabled: true\nsource: 256KiB\nexecution: {concurrency: 1, output: 4KiB, probe: 4KiB, capabilities: [file]}\nmodules: []\n"), &modules); err != nil {
		t.Fatal(err)
	}
	if _, err = modules.policy("shop"); err == nil || !strings.Contains(err.Error(), "INVALID_FIELD") {
		t.Fatal("reserved modules key accepted", err)
	}
	modules.Modules = reservedKey{}
	if _, err = modules.policy("shop"); err != nil {
		t.Fatal("small policy without modules", err)
	}
}
