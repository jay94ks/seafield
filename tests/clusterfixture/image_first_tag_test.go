// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// An app with a volume names its image by a tag. After the tag moves, the old
// container serves until the server has the new image; a tag that cannot be
// resolved leaves it running.
func TestStopFirstWithAMovedTagKeepsServing(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	registry := tagRegistry(t)
	x := stopFirstGateway(t)
	catalog, err := x.c.Policy.Catalog(x.state())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	x.c.Change(0, "trust-test-registry", "set-trust", tenant.Revision, control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: registry.host, Repository: "**"}}})

	publish := func(digest string) {
		var cfg dockerspec.DockerOCIImage
		cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
		x.c.Nodes[0].Engine.Publish(cfg, digest)
	}
	deploy := func(id, image, mode string) {
		t.Helper()
		doc := "name: web\nx-sfc:\n  ingress:\n  - node: " + x.c.Nodes[1].ID + "\n    host: web.example\n    service: web\n    port: 8080\n    health: /readyz\nservices:\n  web:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + mode + "}\n    networks: {app: {}}\n    volumes: [data:/data]\n    x-sfc: {node: " + x.c.Nodes[0].ID + ", ready: {http: /readyz, port: 8080}}\nnetworks:\n  app: {external: true, name: lan}\nvolumes:\n  data: {x-sfc: {uid: 10001, gid: 10001, mode: \"0750\"}}\n"
		gatewayAccept(t, x.c, id, doc)
	}
	tag := registry.host + "/web:prod"
	first := registry.push("prod", "first")
	publish(first)
	deploy("tag-1", tag, "one")
	x.replaced("one")
	x.forget()

	// The tag moves to an image the server does not have yet.
	second := registry.push("prod", "second")
	original := x.containers()
	deploy("tag-2", tag, "two")
	x.waitsForTag(original)
	time.Sleep(8 * time.Second)
	x.unbroken()
	publish(second)
	x.replaced("two")
	if now := x.containers(); len(now) != 1 || now[0] == original[0] {
		t.Fatal("not replaced", original, now)
	}

	// A tag that does not exist, and of which the server has no copy.
	x.forget()
	original = x.containers()
	deploy("tag-3", registry.host+"/web:absent", "three")
	x.c.Wait("the registry is asked for the absent tag", func() bool { return registry.asked("absent") })
	time.Sleep(15 * time.Second)
	x.unbroken()
	if now := x.containers(); len(now) != 1 || now[0] != original[0] {
		t.Fatal("the original was touched for a tag that does not resolve", original, now)
	}
	apps, err := x.c.Policy.Apps(x.state())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := apps.Execution("shop", "web")
	view := x.waiting()
	t.Log("absent tag:", e.Status(), strings.Join(view, " | "))
	// A corrected deploy takes over.
	deploy("tag-4", tag, "four")
	x.replaced("four")
}

// waitsForTag waits until the deploy holds its wave for the image, and checks
// that the original still runs.
func (x *stopFirst) waitsForTag(original []string) {
	x.t.Helper()
	x.c.Wait("the wave waits for the image", func() bool {
		apps, err := x.c.Policy.Apps(x.state())
		if err != nil {
			x.t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		_, _, fetching := e.Fetching()
		return fetching
	})
	if now := x.containers(); len(now) != 1 || len(original) != 1 || now[0] != original[0] {
		x.t.Fatal("the original was touched while waiting", original, now)
	}
}

// waiting is what app show says the current deploy waits for.
func (x *stopFirst) waiting() []string {
	apps, err := x.c.Policy.Apps(x.state())
	if err != nil {
		x.t.Fatal(err)
	}
	client, session := x.c.AdminSession()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := client.AppOperation(ctx, x.c.Peer(0), session, "shop", control.AppOperationRequest{App: "web", ID: apps.Records()[0].Operation.ID})
	if err != nil {
		x.t.Fatal(err)
	}
	return reply.Operation.Waiting
}

// testRegistry is a registry that serves one repository's tags.
type testRegistry struct {
	host string
	mu   sync.Mutex
	tags map[string][]byte
	seen map[string]bool
	// stall leaves every manifest request unanswered while it is set.
	stall atomic.Bool
}

// push points tag at a new image manifest and returns its digest reference.
func (r *testRegistry) push(tag, content string) string {
	config := []byte(`{"label":"` + content + `"}`)
	manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:%x","size":%d},"layers":[]}`, sha256.Sum256(config), len(config)))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tags[tag] = manifest
	return fmt.Sprintf("%s/web@sha256:%x", r.host, sha256.Sum256(manifest))
}

func (r *testRegistry) asked(tag string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[tag]
}

func (r *testRegistry) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if q.URL.Path == "/v2/" {
		return
	}
	name, ok := strings.CutPrefix(q.URL.Path, "/v2/web/manifests/")
	for r.stall.Load() {
		select {
		case <-q.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	r.mu.Lock()
	r.seen[name] = true
	body := r.tags[name]
	for _, manifest := range r.tags {
		if fmt.Sprintf("sha256:%x", sha256.Sum256(manifest)) == name {
			body = manifest
		}
	}
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if !ok || body == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`))
		return
	}
	w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	w.Header().Set("Docker-Content-Digest", fmt.Sprintf("sha256:%x", sha256.Sum256(body)))
	_, _ = w.Write(body)
}

// registryCertificate is one for the whole test process: the system roots are
// read once, so a second certificate would not be trusted.
var registryCertificate = sync.OnceValues(func() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test registry"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
})

func writeRegistryRoots(name string) error {
	certificate, err := registryCertificate()
	if err != nil {
		return err
	}
	return os.WriteFile(name, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]}), 0o600)
}

// trustRegistryCertificate reads the system roots of this process with
// registryCertificate among them. They are read once, by whichever test needs
// them first, so this runs before every test.
func trustRegistryCertificate() error {
	dir, err := os.MkdirTemp("", "registry-roots")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "roots.pem")
	if err := writeRegistryRoots(name); err != nil {
		return err
	}
	old, had := os.LookupEnv("SSL_CERT_FILE")
	if err := os.Setenv("SSL_CERT_FILE", name); err != nil {
		return err
	}
	_, err = x509.SystemCertPool()
	if had {
		return errors.Join(err, os.Setenv("SSL_CERT_FILE", old))
	}
	return errors.Join(err, os.Unsetenv("SSL_CERT_FILE"))
}

// tagRegistry serves over TLS on this host with registryCertificate. Child
// nodes started after it trust the certificate through SSL_CERT_FILE; this
// process does since trustRegistryCertificate.
func tagRegistry(t *testing.T) *testRegistry {
	t.Helper()
	certificate, err := registryCertificate()
	if err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err = writeRegistryRoots(roots); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", roots)
	r := &testRegistry{tags: map[string][]byte{}, seen: map[string]bool{}}
	server := httptest.NewUnstartedServer(r)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	t.Cleanup(server.Close)
	r.host = strings.TrimPrefix(server.URL, "https://")
	return r
}
