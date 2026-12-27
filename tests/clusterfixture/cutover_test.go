// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/tests/enginefake"
)

// The move from an old line to this one, with both builds' own programs
// (docs/guides/migrating-to-0.2.md). SFC_CUTOVER_OLD and SFC_CUTOVER_NEW are
// directories holding sfcd and sfcli of each build. SFC_CUTOVER_WITHOUT
// leaves seed items out while an export cannot carry them yet: a comma list
// of managed-dns, dns-record, deleted-tenant, hosted-registry, volume, secret-change (the secret changed between the
// two exports).
func TestCutoverRehearsal(t *testing.T) {
	oldDir, newDir := os.Getenv("SFC_CUTOVER_OLD"), os.Getenv("SFC_CUTOVER_NEW")
	if oldDir == "" || newDir == "" {
		t.Skip("set SFC_CUTOVER_OLD and SFC_CUTOVER_NEW to the directories of the two builds")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	if !AsEngine(t) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// Four servers and one that only takes ingress.
	s := NewServers(t, ctx, "node-a", "node-b", "node-c", "node-d", "edge")

	// The fake engine does not turn forwarding on, as the real one does: the
	// copies of the API reach the database on another server through it.
	for _, n := range s.All {
		if out, err := n.Command("sh", "-c", "echo 1 > /proc/sys/net/ipv4/ip_forward").CombinedOutput(); err != nil {
			t.Fatal(n.Name, err, string(out))
		}
	}
	old := s.CLI("old", filepath.Join(oldDir, "sfcli"))
	oldNodes := startCluster(t, s, old, "old", filepath.Join(oldDir, "sfcd"), 7443, ingressOn)
	seed(t, s, old)

	// Step 2, the part that needs no new cluster: the setting gates the
	// export, and the check reads every item without writing anything.
	if _, err := old.Try("cluster", "export", "--check"); err == nil {
		t.Fatal("exported while the cluster is not exportable")
	} else {
		t.Log("refused while off:", err)
	}
	old.Must("cluster", "exportable", "on", "-y")
	out, err := old.Try("cluster", "export", "--check")
	t.Log("export --check:\n" + out)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: the new cluster stands by on the same servers, beside the old one.
	next := s.CLI("new", filepath.Join(newDir, "sfcli"))
	newNodes := startCluster(t, s, next, "new", filepath.Join(newDir, "sfcd"), 7444, func(n *Server) func(*config.Node) {
		return func(c *config.Node) {
			ingressOn(n)(c)
			c.Standby = true
		}
	})
	recipients := filepath.Join(next.home, "recipients.json")
	var shown string
	waitFor(t, s, "the recipients file", func() (err error) {
		_ = os.Remove(recipients)
		shown, err = next.Try("cluster", "import-recipients", "show", "--out", recipients, "-y")
		return err
	})
	t.Log("recipients:\n" + shown)
	fingerprint := regexp.MustCompile(`\b[0-9a-f]{32}\b`).FindString(shown)
	if fingerprint == "" {
		t.Fatal("no fingerprint in", shown)
	}
	if err := answers(s.All[len(s.All)-1], "web.shop.test"); err != nil {
		t.Fatal("the old cluster stopped serving while the new one was made:", err)
	}

	// Step 2: export.
	bundle := filepath.Join(old.home, "bundle")
	// The export refuses a server that merges image blobs: what a registry
	// keeps in the shared store is not exported. The refusal says what to do.
	old.Must("node", "image-merge", "set", "node-a", "off", "-y")
	if seeded("hosted-registry") {
		old.Must("--tenant", "shop", "registry", "stop", "shop-registry", "-y")
		old.Must("--tenant", "shop", "registry", "start", "shop-registry", "-y")
	}

	// A server registers its default storage root some time after it starts,
	// and an export that runs into that registration is refused.
	waitFor(t, s, "an export", func() (err error) {
		_ = os.RemoveAll(bundle)
		out, err = old.Try("cluster", "export", "--out", bundle, "--import-recipients", recipients, "--import-recipients-fingerprint", fingerprint)
		if err != nil {
			t.Log("export:\n" + out)
		}
		return err
	})
	t.Log("export:\n" + out)
	if err := filepath.WalkDir(bundle, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte("secret-marker-7f3a9c")) || bytes.Contains(data, []byte("PRIVATE KEY")) {
			t.Error("plain secret in", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if keep := os.Getenv("SFC_CUTOVER_KEEP"); keep != "" {
		if err := os.CopyFS(keep, os.DirFS(bundle)); err != nil {
			t.Fatal(err)
		}
	}
	// Step 3: the new build reads the bundle and plans, changing nothing.
	checkUnreadKinds(t, bundle)
	t.Log("import --check:\n" + next.Must("cluster", "import", "--check", bundle))
	before := next.Must("tenant", "list") + next.Must("node", "list")
	out, err = next.Try("cluster", "import", "--dry-run", bundle)
	t.Log("import --dry-run:\n" + out)
	// The old cluster still runs, so the dry run ends in an error: the image
	// check is what decides here.
	if !strings.Contains(out, "image check: OK") {
		t.Fatal("the image check did not pass:", err)
	}
	if after := next.Must("tenant", "list") + next.Must("node", "list"); after != before {
		t.Error("a dry run changed the new cluster:\n" + before + "\n" + after)
	}

	// Each app's address is asked without pause from here on: what it did
	// not answer is that app's outage.
	edge := s.All[len(s.All)-1]
	outage := watchOutage(t,
		probe{"web.shop.test", func() error { return answers(edge, "web.shop.test") }},
		probe{"api.shop.test", func() error { return answers(edge, "api.shop.test") }},
		probe{"db", func() error { return dbAnswers(s.All[1]) }})
	step := func(name string, f func()) {
		start := time.Now()
		f()
		t.Logf("STEP %s: %s", name, time.Since(start).Round(time.Second/10))
	}
	// First import, the old cluster serving: everything but volumes and apps.
	step("first import", func() {
		out, err = next.Try("cluster", "import", bundle, "-y")
		t.Log("first import:\n" + out)
		if err != nil {
			t.Fatal(err)
		}
	})
	// The old cluster changes before the last export: the last bundle brings
	// both, which the new cluster takes only while it still waits.
	changed := filepath.Join(old.home, "lan.yaml")
	lan, err := os.ReadFile(changed)
	if err != nil {
		t.Fatal(err)
	}
	lan = bytes.Replace(lan, []byte("members:\n"), []byte("members:\n  node-c: {subnet: 10.199.3.0/24}\n"), 1)
	if err := os.WriteFile(changed, lan, 0o600); err != nil {
		t.Fatal(err)
	}
	old.Must("tenant", "set", "shop", "--nodes", "node-a,node-b,node-c", "-y")
	old.Must("node", "quota", "set", "node-c", "--cpu", "2", "--memory", "1GiB", "--networks", "2", "--consumers", "128", "--packet-queue", "64", "--packet-queue-bytes", "1MiB", "-y")
	old.Must("tenant", "quota", "set", "shop", "node-c", "--cpu", "2", "--memory", "1GiB", "--consumers", "96", "-y")
	t.Log("network update:\n" + old.Must("--tenant", "shop", "network", "update", "-f", changed, "-y"))
	if seeded("secret-change") {
		token := filepath.Join(old.home, "token2")
		if err := os.WriteFile(token, []byte("secret-marker-second-51d0"), 0o600); err != nil {
			t.Fatal(err)
		}
		old.Must("--tenant", "shop", "secret", "put", "token", "value", "--file", "value="+token, "-y")
	}
	// Last export, checked before anything stops.
	final := filepath.Join(old.home, "final")
	step("last export", func() {
		old.Must("cluster", "export", "--out", final, "--import-recipients", recipients, "--import-recipients-fingerprint", fingerprint)
		next.Must("cluster", "import", "--check", final)
		out, err = next.Try("cluster", "import", "--dry-run", final)
		if !strings.Contains(out, "image check: OK") {
			t.Fatal("the image check of the last bundle did not pass:", out, err)
		}
	})
	// The last bundle goes in while the old cluster still serves: a refusal
	// comes before anything stops. Volumes and apps stay for later.
	var last string
	step("last import", func() {
		out, err = next.Try("cluster", "import", final, "-y")
		t.Log("last import:\n" + out)
		last = out
		if err != nil {
			t.Fatal(err)
		}
	})
	if shown := next.Must("--tenant", "shop", "network", "show", "lan"); !strings.Contains(shown, "10.199.3.0/24") {
		t.Fatal("the changed network did not arrive:\n" + shown)
	}
	stopped := time.Now()
	step("old sfcd stops", func() {
		// All at once, as an operator would: stopped one after another, the
		// last ones wait for a leader that can no longer be elected.
		var all sync.WaitGroup
		for _, d := range oldNodes {
			all.Go(d.Stop)
		}
		all.Wait()
	})
	oldFlags := []string{}
	for _, d := range oldNodes {
		oldFlags = append(oldFlags, "--old-root-node", d.Server.Name+"="+filepath.Join(filepath.Dir(d.Config), "state"), "--old-socket", d.Socket)
	}
	step("standby off", func() {
		for _, d := range newNodes {
			d.Stop()
			// One at a time, so the new cluster keeps its quorum.
			standbyOff(t, d)
			d.Run(s)
		}
	})
	step("second import", func() {
		// The limit is not carried by the export: without it a volume that has
		// a size is refused.
		next.Must("--tenant", "shop", "volume", "backup", "limits", "set", "--all", "--node", "node-a", "--volume-size", "1GiB", "--volumes", "16", "-y")
		out, err = next.Try(append([]string{"cluster", "import", final, "-y"}, oldFlags...)...)
		t.Log("second import:\n" + out)
		if err != nil {
			t.Fatal(err)
		}
		// Only what needs the old cluster stopped is left. A few items are
		// adopted again by every run; the last import named those too.
		for line := range strings.Lines(out) {
			if kind, ok := strings.CutPrefix(strings.TrimSpace(line), "adopted "); ok &&
				!strings.Contains(last, "adopted "+kind) && !strings.HasPrefix(kind, "volume") && !strings.HasPrefix(kind, "app") && !strings.HasPrefix(kind, "hosted") {
				t.Error("adopted only after the switch: " + kind)
			}
		}
	})
	// The import leaves the apps that were running down and says how to
	// start them.
	step("apps up", func() {
		// The export does not carry a server's gateway settings: they are set
		// again (the export says so).
		edge := s.All[len(s.All)-1]
		settings := filepath.Join(next.home, "gateways.yaml")
		if err := os.WriteFile(settings, []byte("version: 1\nexternal:\n  enabled: true\n  addresses: ["+edge.Address+"]\n  ports: [80]\n  listeners:\n  - {id: http, address: \""+edge.Address+":80\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Log("gateways: " + next.Must("ingress", "gateways", "set", "edge", "-f", settings, "-y"))
		for _, app := range []string{"db", "web", "api"} {
			t.Log("app up: " + next.Must("app", "up", "--tenant", "shop", app, "--no-wait", "-y"))
		}
	})
	for _, app := range []string{"web", "api"} {
		host := app + ".shop.test"
		step(host+" served", func() {
			waitFor(t, s, host+" on the new cluster", func() error {
				err := answers(edge, host)
				if err != nil {
					out, _ := next.Try("--tenant", "shop", "app", "show", app)
					err = fmt.Errorf("%w\n%s", err, out)
				}
				return err
			})
		})
	}
	waitFor(t, s, "the database on the new cluster", func() error { return dbAnswers(s.All[1]) })
	t.Logf("STEP from old sfcd stop to every app: %s", time.Since(stopped).Round(time.Second/10))
	// An app that answered once may stop again while its other copy starts:
	// the rows are read once every one has answered for a while on end.
	waitFor(t, s, "every app to answer steadily", func() error {
		for since := time.Now(); time.Since(since) < 5*time.Second; time.Sleep(100 * time.Millisecond) {
			for _, p := range outage.probes {
				if err := p.ask(); err != nil {
					return fmt.Errorf("%s: %w", p.name, err)
				}
			}
		}
		return nil
	})
	outage.report("cutover", stopped)
	step("cutover close", func() {
		for _, d := range newNodes {
			d.Must(s, "cutover", "close")
		}
	})
}

// outageWatch asks each app's address over and over and keeps the longest
// stretch without an answer.
type outageWatch struct {
	t      *testing.T
	hosts  []string
	probes []probe
	stop   context.CancelFunc
	done   sync.WaitGroup
	mu     sync.Mutex
	gaps   map[string][]gap
}

type gap struct{ from, to time.Time }

// probe is one row of the outage table.
type probe struct {
	name string
	ask  func() error
}

func watchOutage(t *testing.T, probes ...probe) *outageWatch {
	ctx, cancel := context.WithCancel(context.Background())
	w := &outageWatch{t: t, probes: probes, stop: cancel, gaps: map[string][]gap{}}
	for _, p := range probes {
		w.hosts = append(w.hosts, p.name)
		w.done.Go(func() {
			var down time.Time
			for ctx.Err() == nil {
				at := time.Now()
				err := p.ask()
				switch {
				case err != nil && down.IsZero():
					down = at
				case err == nil && !down.IsZero():
					w.add(p.name, gap{down, time.Now()})
					down = time.Time{}
				}
				time.Sleep(100 * time.Millisecond)
			}
			if !down.IsZero() {
				w.add(p.name, gap{from: down})
			}
		})
	}
	t.Cleanup(cancel)
	return w
}

func (w *outageWatch) add(host string, g gap) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gaps[host] = append(w.gaps[host], g)
}

// report prints one row per app: when its address stopped answering, counted
// from since, and for how long.
func (w *outageWatch) report(name string, since time.Time) {
	w.stop()
	w.done.Wait()
	round := func(d time.Duration) time.Duration { return d.Round(time.Second / 10) }
	for _, host := range w.hosts {
		if len(w.gaps[host]) == 0 {
			w.t.Logf("OUTAGE %s %s: none", name, host)
			continue
		}
		for _, g := range w.gaps[host] {
			if g.to.IsZero() {
				w.t.Errorf("OUTAGE %s %s: from %s on, no answer by the end", name, host, round(g.from.Sub(since)))
				continue
			}
			w.t.Logf("OUTAGE %s %s: from %s on, %s", name, host, round(g.from.Sub(since)), round(g.to.Sub(g.from)))
		}
	}
}

// checkUnreadKinds fails on a kind of the bundle this tree's importer does not
// read, at which `import --check` stops.
func checkUnreadKinds(t *testing.T, bundle string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(bundle, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var unread []string
	for _, name := range names {
		kind := strings.TrimSuffix(filepath.Base(name), ".json")
		if kind != "manifest" && !slices.Contains(exportbundle.Kinds, kind) {
			unread = append(unread, kind)
		}
	}
	if len(unread) > 0 {
		t.Errorf("kinds in the bundle that import does not read: %q", unread)
	}
}

// standbyOff edits the node file of a daemon that stands by.
func standbyOff(t *testing.T, d *Daemon) {
	t.Helper()
	raw, err := os.ReadFile(d.Config)
	if err != nil {
		t.Fatal(err)
	}
	var c config.Node
	if err := yaml.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.Standby = false
	if raw, err = yaml.Marshal(c); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Config, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ingressOn makes the edge server take ingress on its own address.
func ingressOn(n *Server) func(*config.Node) {
	return func(c *config.Node) {
		if n.Name != "edge" {
			return
		}
		enginefake.EnableIngress(c, "gateways:\n  external:\n    enabled: true\n    addresses: ["+n.Address+"]\n    ports: [80]\n    listeners:\n      - id: http\n        address: "+n.Address+":80\n")
	}
}

const webImage = "docker.io/library/nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const webApp = `name: web
x-sfc:
  ingress:
  - {node: edge, host: web.shop.test, service: web, port: 8080, health: /readyz}
services:
  web:
    image: ` + webImage + `
    command: [/web]
    cpus: 0.1
    mem_limit: 16m
    networks: {app: {ipv4_address: 10.199.1.10}}
    volumes: [{type: volume, source: data, target: /data}]
    x-sfc: {node: node-a, ready: {http: /readyz, port: 8080}}
networks:
  app: {external: true, name: lan}
volumes:
  data:
    x-sfc: {node: node-a, uid: 10001, gid: 10001, mode: "0750"}
`

// seeded reports whether SFC_CUTOVER_WITHOUT keeps item in the seed.
func seeded(item string) bool {
	return !slices.Contains(strings.Split(os.Getenv("SFC_CUTOVER_WITHOUT"), ","), item)
}

// seed gives the old cluster one of each thing the move carries.
func seed(t *testing.T, s *Servers, cli *CLI) {
	t.Helper()
	var image dockerspec.DockerOCIImage
	image.Config.User, image.Config.Cmd, image.Config.Env = "10001:10001", []string{"/web"}, []string{"PATH=/usr/bin"}
	for _, n := range s.All {
		// A built sfcd has no test image source: the image is on the engine.
		n.Engine.AddImage(image, webImage)
		n.Engine.Publish(image, webImage)
	}
	file := func(name, content string) string {
		path := filepath.Join(cli.home, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	with := seeded
	// Books move by themselves while nodes report, so each step is retried.
	run := func(args ...string) {
		t.Helper()
		waitFor(t, s, strings.Join(args, " "), func() error {
			_, err := cli.Try(append(args, "-y")...)
			return err
		})
	}
	run("tenant", "create", "shop", "--nodes", "node-a,node-b")
	run("context", "set", "old", "--tenant", "shop")
	run("node", "quota", "set", "node-a", "--cpu", "2", "--memory", "1GiB", "--networks", "2", "--consumers", "128", "--packet-queue", "64", "--packet-queue-bytes", "1MiB")
	run("tenant", "quota", "set", "shop", "node-a", "--cpu", "2", "--memory", "1GiB", "--consumers", "96")
	run("node", "quota", "set", "node-b", "--cpu", "2", "--memory", "1GiB", "--networks", "2", "--consumers", "128", "--packet-queue", "64", "--packet-queue-bytes", "1MiB")
	run("tenant", "quota", "set", "shop", "node-b", "--cpu", "2", "--memory", "1GiB", "--consumers", "96")
	lan := "version: 1\nname: lan\nmembers:\n  node-a: {subnet: 10.199.1.0/24}\n  node-b: {subnet: 10.199.2.0/24}\n"
	if with("managed-dns") {
		lan += "dns:\n  zone: shop.sfc.test\n"
	}
	run("network", "create", "-f", file("lan.yaml", lan))
	run("ingress", "domain", "add", "shop.test", "--owner", "shop")
	if with("dns-record") {
		// A record written by hand; manage takes no -y.
		cli.Must("manage", "apply", "--request-id", "record-www", "--change", file("record.json", `{"schema":1,"action":"dns-record-add","expected":0,"payload":{"Domain":"shop.test","Record":{"ID":"www","Name":"www","Kind":"host-v4","Slots":[{"ID":"a","Manual":true,"SourceText":"203.0.113.9"}]}}}`))
	}
	if with("deleted-tenant") {
		run("tenant", "create", "gone", "--nodes", "node-b")
		run("tenant", "delete", "gone")
	}
	chain, key := selfSigned(t, "web.shop.test")
	edge := s.All[len(s.All)-1]
	run("ingress", "gateways", "set", "edge", "-f", file("gateways.yaml", "version: 1\nexternal:\n  enabled: true\n  addresses: ["+edge.Address+"]\n  ports: [80]\n  listeners:\n  - {id: http, address: \""+edge.Address+":80\"}\n"))
	run("certificate", "import", "--chain", file("chain.pem", chain), "--key", file("key.pem", key))
	run("secret", "init", "root")
	run("secret", "group", "create", "app-secrets", "--parent", "root")
	run("secret", "create", "token", "--parent", "app-secrets", "--key", "value")
	run("secret", "put", "token", "value", "--file", "value="+file("token", "secret-marker-7f3a9c"))
	app := webApp
	if seeded("volume") {
		// Files go in before a service uses the volume.
		run("volume", "backup", "limits", "set", "--all", "--node", "node-a", "--volume-size", "1GiB", "--volumes", "16")
		run("volume", "create", "web/data", "--node", "node-a", "--uid", "10001", "--gid", "10001", "--size", "64MiB")
		run("volume", "files", "put", "web/data", file("data.bin", "volume-marker-51c2"), "data.bin")
	} else {
		app, _, _ = strings.Cut(app, "volumes:\n  data:")
		app = strings.Replace(app, "    volumes: [{type: volume, source: data, target: /data}]\n", "", 1)
	}
	run("app", "deploy", "-f", file("app.yaml", app), "--no-wait", "--force")

	apiChain, apiKey := selfSigned(t, "api.shop.test")
	run("certificate", "import", "--chain", file("api-chain.pem", apiChain), "--key", file("api-key.pem", apiKey))
	serveApps(t, s)
	// The database is deployed first: the API answers only while it reaches it.
	run("app", "deploy", "-f", file("db.yaml", dbApp), "--no-wait", "--force")
	waitFor(t, s, "the database", func() error { return dbAnswers(s.All[1]) })
	run("app", "deploy", "-f", file("api.yaml", apiApp), "--no-wait", "--force")
	for _, host := range []string{"web.shop.test", "api.shop.test"} {
		waitFor(t, s, host, func() error {
			err := answers(edge, host)
			if err != nil {
				out, _ := cli.Try("app", "show", strings.TrimSuffix(host, ".shop.test"))
				err = fmt.Errorf("%w\n%s", err, out)
			}
			return err
		})
	}
	seedSettings(t, cli, file, run)
	t.Log("seeded:\n" + cli.Must("app", "list") + cli.Must("volume", "list") + cli.Must("certificate", "list"))
}

// seedSettings sets one item of every other kind the old cluster exports.
func seedSettings(t *testing.T, cli *CLI, file func(string, string) string, run func(...string)) {
	t.Helper()
	disk := filepath.Join(cli.home, "disk")
	if err := os.MkdirAll(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	run("node", "storage", "add", "node-a", "data", "--path", disk, "--all-tenants", "--allow-system-disk")
	run("registry", "external", "add", "hub", "--authority", "docker.io")
	run("egress", "allow", "add", "mirror.shop.test")
	run("firewall", "allow", "tcp/8443", "--comment", "rehearsal")
	run("backup-store", "add", "node-a/nightly", "--path", filepath.Join(cli.home, "backups"), "--all-tenants")
	cli.Must("user", "create", "dev", "-y")
	cli.Must("wallet", "generate", "--name", "dev")
	var public struct{ Key []byte }
	if err := json.Unmarshal([]byte(cli.Must("wallet", "public", "dev")), &public); err != nil {
		t.Fatal(err)
	}
	run("user", "key", "add", "dev", "laptop", "--public-key", hex.EncodeToString(public.Key), "--card-out", filepath.Join(cli.home, "card.png"))
	run("diagnostics", "grant", "dev", "--node", "node-a")
	run("node", "image-merge", "set", "node-a", "on")
	run("node", "shell", "grant", "dev", "node-a")
	run("lifecycle", "policy", "set", "-f", file("lifecycle-policy.yaml", "version: 1\nenabled: true\nsource: 256KiB\nexecution:\n  concurrency: 1\n  timeout: 30s\n  memory: 32MiB\n  output: 4KiB\n  probe: 4KiB\n  capabilities: [file]\n"))
	if seeded("hosted-registry") {
		chain, key := selfSigned(t, "reg.shop.test")
		run("certificate", "import", "--chain", file("reg-chain.pem", chain), "--key", file("reg-key.pem", key))
		run("volume", "register", "registry-data", "--node", "node-a", "--storage", "data", "--size", "256MiB")
		run("registry", "create", "shop-registry", "--volume", "registry-data", "--authority", "reg.shop.test:5443")
		run("build", "policy", "set", "-f", file("build-policy.yaml", "version: 1\nnodes: {node-a: data}\nconcurrency: 1\ntimeout: 30m\ncpus: 1\nmemory: 512MiB\nworkspace: 1GiB\ncache: 1GiB\nregistry: shop-registry\nplatforms: [linux/amd64]\nbuilder: docker.io/moby/buildkit:v0.35\ncleanup: {threshold: 80%, unused: 14d}\n"))
		run("build", "context", "create", "site", "-f", file("build-context.yaml", "version: 1\nkind: upload\nnode: node-a\nrepository: shop/web\ntags: [latest]\n"))
	}
	run("cluster", "access-policy", "set", "--access-token-lifetime", "2h")
}

// answers asks the gateway on edge for host.
func answers(edge *Server, host string) error {
	req, err := http.NewRequest("GET", "http://"+edge.Address+"/", nil)
	if err != nil {
		return err
	}
	req.Host = host
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil || string(body) != "hello from web" {
		return fmt.Errorf("%s: %s %q %v", host, res.Status, body, err)
	}
	return nil
}

func selfSigned(t *testing.T, host string) (chain, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
}

// waitFor retries step until it succeeds.
func waitFor(t *testing.T, s *Servers, what string, step func() error) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
		err := step()
		if err == nil {
			return
		}
		if time.Now().After(deadline) || s.ctx.Err() != nil {
			t.Fatal(what, ": ", err)
		}
	}
}

// startCluster initializes a cluster on the first server, joins the others
// and makes them voters, all with sfcd and sfcli.
func startCluster(t *testing.T, s *Servers, cli *CLI, line, sfcd string, port int, edit func(*Server) func(*config.Node)) []*Daemon {
	t.Helper()
	var all []*Daemon
	for _, n := range s.All {
		var changes []func(*config.Node)
		if edit != nil {
			changes = append(changes, edit(n))
		}
		all = append(all, s.Daemon(n, line, sfcd, port, changes...))
	}
	first := all[0]
	cli.Must("wallet", "init")
	cli.Must("wallet", "generate", "--name", "admin")
	var public struct{ Key []byte }
	if err := json.Unmarshal([]byte(cli.Must("wallet", "public", "admin")), &public); err != nil {
		t.Fatal(err)
	}
	admin := hex.EncodeToString(public.Key)
	// The import refuses an account the new cluster already has, so its first
	// administrator has a name of its own.
	user := "admin"
	if line == "new" {
		user = "mover"
	}
	out := first.Must(s, "init", "--admin-public-key", admin, "--request-id", "init-"+line)
	t.Log("init:", out)
	first.Run(s)
	cli.Must("context", "add", line, "unix://"+first.Socket, "--key", first.Key, "--wallet-key", "admin", "--user", user)
	cli.Must("enroll-admin", "--user-id", "u-"+user, "--user", user, "--key", "admin", "--request-id", "enroll-"+line)
	cli.Must("login", user)
	var initialized struct{ Cluster string }
	if err := json.Unmarshal([]byte(out[strings.LastIndex(out, "\n{")+1:]), &initialized); err != nil {
		t.Fatal(err, out)
	}
	for _, d := range all[1:] {
		name := d.Server.Name
		// The members book also moves by itself after a join.
		waitFor(t, s, "adding "+name, func() error {
			_, err := cli.Try("node", "add", name, "--endpoint", d.Listen, "--public-key", d.Key)
			return err
		})
		invitation := filepath.Join(filepath.Dir(d.Config), "invitation")
		waitFor(t, s, "invitation of "+name, func() error {
			out, err := cli.Try("node", "invite", name)
			if err != nil {
				return err
			}
			return os.WriteFile(invitation, []byte(out), 0o600)
		})
		d.Must(s, "join", "--cluster", initialized.Cluster, "--source-public-key", first.Key, "--invitation", invitation, "--timeout", "60s")
		d.Run(s)
		waitFor(t, s, "promotion of "+name, func() error {
			_, err := cli.Try("node", "promote", name)
			return err
		})
		// The next join is refused while this promotion is still in flight.
		waitFor(t, s, name+" as a voter", func() error {
			out, err := cli.Try("node", "list")
			if err == nil && strings.Count(out, " yes ") < slices.Index(all, d)+1 {
				err = errors.New(out)
			}
			return err
		})
	}
	waitFor(t, s, "five voters", func() error {
		out, err := cli.Try("node", "list")
		if err == nil && strings.Count(out, " yes ") != len(all) {
			err = errors.New(out)
		}
		return err
	})
	return all
}
