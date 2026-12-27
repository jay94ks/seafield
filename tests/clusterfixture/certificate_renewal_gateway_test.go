// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/userauth"
)

// A certificate renewed while an event stream is open, and again in the
// middle of a deploy: new connections get the new certificate, the open
// stream goes on, and every request is answered.
func TestCertificateRenewalKeepsStreamsAndRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids := ServerIDs(2)
	c := NewIsolatedIDs(t, ctx, ids, Gateway(ids[1]))
	host, _, _ := net.SplitHostPort(c.Nodes[1].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80, 443}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}, {ID: "https", Address: host + ":443", TLS: true}}}
	c.Change(0, "gateways-node-1", "set-node-gateways", 0, control.NodeGatewaysChange{Node: c.Nodes[1].ID, External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	rawDomain, err := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "domain-web.example", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "web.example", Value: rawDomain}}})
	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	gatewayApp(t, c, "web.example")
	containers := func() []string {
		return c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/web"})
	}
	var stops []func()
	done := make(chan struct{})
	defer func() {
		close(done)
		for _, stop := range stops {
			stop()
		}
	}()
	serve := func(ref, body string) {
		c.Wait("a responder in the container of "+body, func() bool {
			stop, err := c.Nodes[0].Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/readyz":
				case "/events":
					w.Header().Set("Content-Type", "text/event-stream")
					for r.Context().Err() == nil {
						if _, err := io.WriteString(w, "data: "+body+"\n\n"); err != nil {
							return
						}
						w.(http.Flusher).Flush()
						select {
						case <-done:
							return
						case <-time.After(200 * time.Millisecond):
						}
					}
				default:
					_, _ = io.WriteString(w, body)
				}
			}))
			if err != nil {
				return false
			}
			stops = append(stops, stop)
			return true
		})
	}
	original := containers()[0]
	serve(original, "one")

	admin, session := c.AdminSession()
	upload := func(request string) string {
		t.Helper()
		chain, key, serial := renewalCertificate(t, "web.example")
		receipt, err := admin.WriteCertificate(ctx, c.Peer(0), session, userauth.CertificateInput{Request: request, Chain: chain, Key: key})
		if err != nil {
			t.Fatal("upload", request, err)
		}
		put, err := control.NewCertRecordPut(receipt, certstore.SourceUpload)
		if err != nil {
			t.Fatal("record", request, err)
		}
		c.Change(0, request, "create-cert-record", 0, put)
		return serial
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "web.example"}}}
	// request is one request on its own connection: the answer and the
	// serial of the certificate the gateway showed.
	request := func() (int, string, string) {
		req, _ := http.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		req.Host = "web.example"
		res, err := client.Do(req)
		if err != nil {
			return 0, err.Error(), ""
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(raw), res.TLS.PeerCertificates[0].SerialNumber.String()
	}
	shows := func(serial string) {
		t.Helper()
		c.Wait("the gateway shows certificate "+serial, func() bool {
			code, _, got := request()
			return code == http.StatusOK && got == serial
		})
	}
	shows(upload("certificate-first"))

	stream, err := tls.Dial("tcp", host+":443", &tls.Config{InsecureSkipVerify: true, ServerName: "web.example", NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err = io.WriteString(stream, "GET /events HTTP/1.1\r\nHost: web.example\r\nAccept: text/event-stream\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(stream)
	// events reads the open stream for d; it fails when the stream ends.
	events := func(d time.Duration) {
		t.Helper()
		seen := 0
		for until := time.Now().Add(d); time.Now().Before(until); {
			_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatal("the open stream ended", err)
			}
			if strings.HasPrefix(line, "data: ") {
				seen++
			}
		}
		if seen == 0 {
			t.Fatal("no event on the open stream")
		}
	}
	events(time.Second)
	shows(upload("certificate-renewed"))
	events(5 * time.Second)
	_ = stream.Close()

	var mu sync.Mutex
	var failed []string
	total := 0
	hammerDone := make(chan struct{})
	var hammer sync.WaitGroup
	hammer.Add(1)
	go func() {
		defer hammer.Done()
		for {
			select {
			case <-hammerDone:
				return
			case <-time.After(50 * time.Millisecond):
			}
			code, body, _ := request()
			mu.Lock()
			total++
			if code != http.StatusOK {
				failed = append(failed, time.Now().Format("15:04:05.000")+" "+body)
			}
			mu.Unlock()
		}
	}()
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	gatewayDeploy(t, c, "gw-web-2", "web.example", image, "two")
	c.Wait("the new container runs beside the original", func() bool { return len(containers()) == 2 })
	// The deploy waits for the new container to answer.
	shows(upload("certificate-during-deploy"))
	var next string
	for _, ref := range containers() {
		if ref != original {
			next = ref
		}
	}
	serve(next, "two")
	c.Wait("the deploy succeeds", func() bool {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		e, _ := apps.Execution("shop", "web")
		_, body, _ := request()
		return e.Status() == "Succeeded" && body == "two" && len(containers()) == 1
	})
	close(hammerDone)
	hammer.Wait()
	if len(failed) != 0 {
		t.Fatalf("%d of %d requests failed: %v", len(failed), total, failed[:min(len(failed), 10)])
	}
	t.Log(total, "requests answered")
}

func renewalCertificate(t *testing.T, host string) (chain, key []byte, serial string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	number, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: number, DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, private.Public(), private)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}), number.String()
}
