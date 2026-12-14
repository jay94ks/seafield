// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/logsub"
)

// errUnknownHost is the handshake verdict for a name this gateway has no route
// for. It is ErrRoute to every caller that only asks errors.Is.
var errUnknownHost = fmt.Errorf("%w: no route for this host", ErrRoute)

// errUnroutedDomain is the verdict for a registered domain's own host with no
// route: the handshake looks for the domain's certificate first.
var errUnroutedDomain = fmt.Errorf("%w: registered domain without a route", ErrRoute)

// SetDomainCert turns the registered-domain apex certificate on (the cluster
// has ingress-domain-cert-v1: every node can answer for it).
func (m *Manager) SetDomainCert(on bool) { m.domainCert.Store(on) }

// registeredApex reports whether name is a registered domain here (or one label under it)
// and the cluster feature is on.
func (g *sharedGateway) registeredApex(name string) bool {
	rt := g.manager.tree.Load()
	return g.manager.domainCert.Load() && rt != nil && rt.view.RegisteredHost(name)
}

// retryAfterSeconds is the Retry-After of every 503 the ingress writes itself.
const retryAfterSeconds = "5"

var (
	fallbackOnce sync.Once
	fallbackPair *tls.Certificate
	fallbackErr  error
)

// fallbackCertificate is the certificate an unknown SNI gets so the client can
// read the 404: self-signed, neutral subject (no cluster, node or tenant name),
// generated once per process and never stored.
func fallbackCertificate() (*tls.Certificate, error) {
	fallbackOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			fallbackErr = err
			return
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
		if err != nil {
			fallbackErr = err
			return
		}
		now := time.Now()
		template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "invalid"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
		der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
		if err != nil {
			fallbackErr = err
			return
		}
		fallbackPair = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	})
	return fallbackPair, fallbackErr
}

// unavailable answers 503 with the fixed Retry-After.
func unavailable(w http.ResponseWriter, r *http.Request, detail string) {
	w.Header().Set("Retry-After", retryAfterSeconds)
	errorpage.Error(w, r, detail, http.StatusServiceUnavailable)
}

// answerStatus writes the page of a status the tree chose; a 503 carries Retry-After.
func answerStatus(w http.ResponseWriter, r *http.Request, status int) {
	if status == http.StatusServiceUnavailable {
		unavailable(w, r, http.StatusText(status))
		return
	}
	errorpage.Error(w, r, http.StatusText(status), status)
}

// logUnmatched writes at most one line a minute for requests that have no route.
func (g *sharedGateway) logUnmatched(name string) {
	now := time.Now().Unix()
	last := g.unmatchedLog.Load()
	if now-last < 60 || !g.unmatchedLog.CompareAndSwap(last, now) {
		return
	}
	if len(name) > 100 {
		name = name[:100]
	}
	logsub.Infof(logsub.Ingress, "ingress: no route for host %q (%d unmatched so far; one line a minute)", name, g.unmatched.Load())
}
