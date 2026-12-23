// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// handshake runs one TLS handshake of a client with SNI name against config.
func handshake(t *testing.T, config *tls.Config, name string) (*tls.Certificate, error) {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	_ = b.SetDeadline(time.Now().Add(5 * time.Second))
	go func() { _ = tls.Server(b, config).Handshake() }()
	client := tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if err := client.Handshake(); err != nil {
		return nil, err
	}
	peers := client.ConnectionState().PeerCertificates
	if len(peers) == 0 {
		t.Fatal("no peer certificate")
	}
	return &tls.Certificate{Certificate: [][]byte{peers[0].Raw}, Leaf: peers[0]}, nil
}

func TestUnknownSNIGetsFallbackCertificateKnownHostWithoutCertKeepsAlert(t *testing.T) {
	m := &Manager{}
	config := m.dynamicCertificateConfig(func(_ *tls.ClientHelloInfo, name string) error {
		if name == "known.test" {
			return nil
		}
		return errUnknownHost
	})
	cert, err := handshake(t, config, "nothing.test")
	if err != nil {
		t.Fatal("an unknown SNI must complete the handshake", err)
	}
	if cert.Leaf.Subject.CommonName != "invalid" || len(cert.Leaf.DNSNames) != 0 || len(cert.Leaf.Subject.Organization) != 0 {
		t.Fatal("the fallback names nothing of the cluster", cert.Leaf.Subject)
	}
	again, err := handshake(t, config, "other.test")
	if err != nil || string(again.Certificate[0]) != string(cert.Certificate[0]) {
		t.Fatal("one fallback certificate per process", err)
	}
	// A routed host whose certificate is missing keeps the alert.
	if _, err = handshake(t, config, "known.test"); err == nil || !strings.Contains(err.Error(), "internal error") {
		t.Fatal("a known host without a certificate must be refused with an alert", err)
	}
}

func TestUnknownHostOverHTTPIs404AndLogsAreSampled(t *testing.T) {
	m := &Manager{}
	m.SetTree(1, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{})), treeTestResolver)
	m.OpenTree()
	g := &sharedGateway{manager: m, kind: "local", definition: Listener{ID: "web", Address: "10.0.0.1:80"}, allowed: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}
	for i := 0; i < 3; i++ {
		response := httptest.NewRecorder()
		request := httptest.NewRequest("GET", "http://nothing.test/", nil)
		request.RemoteAddr = "10.1.2.3:1234"
		g.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatal("unknown host", response.Code, response.Body.String())
		}
	}
	if g.unmatched.Load() != 3 || g.unmatchedLog.Load() == 0 {
		t.Fatal("counted and logged once", g.unmatched.Load(), g.unmatchedLog.Load())
	}
}

func TestServiceUnavailableCarriesRetryAfter(t *testing.T) {
	for _, write := range []func(http.ResponseWriter, *http.Request){
		func(w http.ResponseWriter, r *http.Request) { unavailable(w, r, "backend unavailable") },
		func(w http.ResponseWriter, r *http.Request) { answerStatus(w, r, http.StatusServiceUnavailable) },
	} {
		response := httptest.NewRecorder()
		write(response, httptest.NewRequest("GET", "http://x.test/", nil))
		if response.Code != 503 || response.Header().Get("Retry-After") != retryAfterSeconds {
			t.Fatal("503 without Retry-After", response.Code, response.Header())
		}
	}
	response := httptest.NewRecorder()
	answerStatus(response, httptest.NewRequest("GET", "http://x.test/", nil), 404)
	if response.Code != 404 || response.Header().Get("Retry-After") != "" {
		t.Fatal("a 404 has no Retry-After")
	}
}

// A registered domain's own host with no route (novelnote.zip) handshakes with
// the domain's certificate when the cluster has one, else with the fallback;
// a host the cluster knows nothing about always gets the fallback.
func TestUnroutedRegisteredDomainServesItsOwnCertificate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	cert, _ := ingressCertificate(t)
	have := true
	source := fileCertificateSource(cert)
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if !have || host != "example.test" {
			return nil, errors.New("no certificate")
		}
		return source(ctx, host, previous)
	})
	config := m.dynamicCertificateConfig(func(_ *tls.ClientHelloInfo, name string) error {
		if name == "example.test" {
			return errUnroutedDomain
		}
		return errUnknownHost
	})
	leaf, err := handshake(t, config, "example.test")
	if err != nil || leaf.Leaf.Subject.CommonName != "example.test" {
		t.Fatal("the registered domain must answer with its own certificate", err)
	}
	if leaf, err = handshake(t, config, "other.zip"); err != nil || leaf.Leaf.Subject.CommonName != "invalid" {
		t.Fatal("an unknown host gets the fallback", err)
	}
	have = false
	m.certMu.Lock()
	delete(m.certificateCache, "example.test")
	m.certMu.Unlock()
	if leaf, err = handshake(t, config, "example.test"); err != nil || leaf.Leaf.Subject.CommonName != "invalid" {
		t.Fatal("a registered domain without a certificate gets the fallback", err)
	}
}

// A deep name under a registered domain with a certificate handshakes with
// that certificate through the real gateway's admit judgment, and shows the
// cluster's page; a name outside every registered domain gets the fallback.
func TestDeepNameUnderARegisteredDomainServesItsCertificate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetTree(1, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "example.test", tree.DomainValue{})), treeTestResolver)
	m.SetDomainCert(true)
	cert := namedCertificate(t, "my.stg.example.test")
	source := fileCertificateSource(cert)
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if host != "my.stg.example.test" {
			return nil, errors.New("no certificate")
		}
		return source(ctx, host, previous)
	})
	g := &sharedGateway{manager: m, kind: "external", definition: Listener{ID: "web", Address: "10.0.0.1:443", TLS: true}}
	config := m.dynamicCertificateConfig(func(_ *tls.ClientHelloInfo, name string) error {
		if g.registeredApex(name) {
			return errUnroutedDomain
		}
		return errUnknownHost
	})
	if !g.registeredApex("my.stg.example.test") {
		t.Fatal("a deep name is a registered host")
	}
	if leaf, err := handshake(t, config, "my.stg.example.test"); err != nil || leaf.Leaf.Subject.CommonName != "my.stg.example.test" {
		t.Fatal("the deep name must answer with its own certificate", err)
	}
	if leaf, err := handshake(t, config, "api.stg.example.test"); err != nil || leaf.Leaf.Subject.CommonName != "invalid" {
		t.Fatal("a deep name without a certificate gets the fallback", err)
	}
	if leaf, err := handshake(t, config, "other.zip"); err != nil || leaf.Leaf.Subject.CommonName != "invalid" {
		t.Fatal("an unregistered name gets the fallback", err)
	}
}

func TestRegisteredHostNeedsTheFeature(t *testing.T) {
	m := &Manager{}
	m.SetTree(1, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "novelnote.zip", tree.DomainValue{})), treeTestResolver)
	g := &sharedGateway{manager: m, kind: "external", definition: Listener{ID: "web", Address: "10.0.0.1:443", TLS: true}}
	if g.registeredApex("novelnote.zip") {
		t.Fatal("off without the cluster feature")
	}
	m.SetDomainCert(true)
	if !g.registeredApex("novelnote.zip") || !g.registeredApex("www.novelnote.zip") || !g.registeredApex("my.stg.novelnote.zip") || g.registeredApex("8bt.xyz") {
		t.Fatal("a registered domain or any name under it, nothing else")
	}
}

// namedCertificate is a self-signed certificate for one name, on disk.
func namedCertificate(t *testing.T, name string) Certificate {
	t.Helper()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	pk, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	d := t.TempDir()
	c := Certificate{filepath.Join(d, "cert.pem"), filepath.Join(d, "key.pem")}
	if e = os.WriteFile(c.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(c.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}), 0600); e != nil {
		t.Fatal(e)
	}
	return c
}

// Mixed versions: a gateway that asks a voter which still judges the old way
// is refused the key and serves the fallback; once the voter is upgraded the
// same gateway serves the certificate by itself, without a restart.
func TestDeepNameRecoversWhenTheVoterIsUpgraded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetTree(1, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "example.test", tree.DomainValue{})), treeTestResolver)
	m.SetDomainCert(true)
	source := fileCertificateSource(namedCertificate(t, "my.stg.example.test"))
	var upgraded atomic.Bool
	m.SetCertificateSource(func(ctx context.Context, host string, previous []CertificateVersion) ([]CertificateVersion, error) {
		if !upgraded.Load() {
			return nil, errors.New("the voter refused the key")
		}
		return source(ctx, host, previous)
	})
	backoff := certificateFailureBackoff
	certificateFailureBackoff = 50 * time.Millisecond
	defer func() { certificateFailureBackoff = backoff }()
	g := &sharedGateway{manager: m, kind: "external", definition: Listener{ID: "web", Address: "10.0.0.1:443", TLS: true}}
	config := m.dynamicCertificateConfig(func(_ *tls.ClientHelloInfo, name string) error {
		if g.registeredApex(name) {
			return errUnroutedDomain
		}
		return errUnknownHost
	})
	if leaf, err := handshake(t, config, "my.stg.example.test"); err != nil || leaf.Leaf.Subject.CommonName != "invalid" {
		t.Fatal("a refused key: the fallback, not a failed handshake", err)
	}
	upgraded.Store(true)
	deadline := time.Now().Add(10 * time.Second)
	for {
		leaf, err := handshake(t, config, "my.stg.example.test")
		if err == nil && leaf.Leaf.Subject.CommonName == "my.stg.example.test" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the gateway did not recover without a restart", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Domain first, app later, under the same gateway and without a restart: a
// host under a registered domain with a certificate and no route answers the
// cluster's 404 with its own certificate; once the app is deployed and its
// route committed, the same host reaches the app with the same certificate.

// Domain first, app later, under the same gateway and without a restart: a
// host under a registered domain with a certificate and no route answers the
// cluster's 404 with its own certificate; once the app is deployed and its
// route committed, the same host reaches the app with the same certificate.
func TestHostServes404WithItsCertificateThenTheAppOnceDeployed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "the app") }))
	defer backend.Close()
	const name = "my.stg.example.test"
	m, err := openWithCertificates(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{}, namedCertificate(t, name))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetDomainCert(true)
	endpoint := netip.MustParseAddrPort(ingressPort(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{endpoint.Addr()}, Ports: []uint16{endpoint.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: endpoint.String(), TLS: true}}}}, nil); err != nil {
		t.Fatal(err)
	}
	m.SetNodeBind("127.0.0.1:1")
	address := name + ":" + strconv.Itoa(int(endpoint.Port()))
	// A tree with only a domain already opens the listener.
	domain := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "example.test", tree.DomainValue{}))
	m.SetTree(2, domain, treeTestResolver)
	m.OpenTree()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", endpoint.String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13},
	}}
	defer client.CloseIdleConnections()
	get := func() (code int, body, subject string) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+address+"/", nil)
		res, err := client.Do(req)
		if err != nil {
			return -1, err.Error(), ""
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.TLS.PeerCertificates[0].Subject.CommonName
	}
	until := func(code int) (string, string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			c, body, subject := get()
			if c == code {
				return body, subject
			}
			if time.Now().After(deadline) {
				t.Fatalf("answered %d (%s), want %d", c, body, code)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if _, subject := until(404); subject != name {
		t.Fatalf("no route yet: the certificate is %q, want the host's own", subject)
	}
	spec := sharedTestSpec("team", "app", name, backend.URL)
	spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	to := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app", Service: "web", Port: 8080}}}}
	m.SetTree(3, treeApply(t, domain, treeOp(t, tree.OpSlotAdd, address, to)), treeTestResolver)
	body, subject := until(200)
	if body != "the app" || subject != name {
		t.Fatalf("after the deploy: body %q certificate %q", body, subject)
	}
}
