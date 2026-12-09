// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A managed registry on a private CA (lab: leaf CN=reg.vt.lab.test from
// "lab test CA"): sfcd trusts exactly the store's leaf certificate, and
// without it the refusal says the certificate does not verify (INVALID_CA),
// not UNAVAILABLE.
func TestManagedRegistryLeafFromAPrivateCAIsTrustedByItself(t *testing.T) {
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "lab test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "reg.vt.lab.test"}, DNSNames: []string{"reg.vt.lab.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
		w.WriteHeader(http.StatusOK)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}}}
	server.StartTLS()
	defer server.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "https://"))
	authority, address := "reg.vt.lab.test:"+port, "127.0.0.1:"+port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	plain, err := NewAt(authority, address, []byte("task"), []byte("token"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if code := ResultCode(plain.Login(ctx)); code != "INVALID_CA" {
		t.Fatal("a private CA certificate must be refused as INVALID_CA", code)
	}
	leaf := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	trusting, err := NewAt(authority, address, []byte("task"), []byte("token"), leaf)
	if err != nil {
		t.Fatal(err)
	}
	defer trusting.Close()
	if err = trusting.Login(ctx); err != nil {
		t.Fatal("the store's own leaf certificate is trusted", err)
	}
}
