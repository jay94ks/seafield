// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A registry the cluster knows is reached at its address with no DNS entry for
// its authority; TLS still checks the certificate against the authority name.
func TestNewAtDialsTheKnownAddress(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/" {
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	// httptest's certificate names example.com; it does not resolve here.
	a, err := NewAt("example.com:"+port, server.Listener.Addr().String(), nil, nil, ca)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Login(context.Background()); err != nil {
		t.Fatalf("login at the known address: %v", err)
	}
	wrong, err := NewAt("wrong.test:"+port, server.Listener.Addr().String(), nil, nil, ca)
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Close()
	if err := wrong.Login(context.Background()); err == nil {
		t.Fatal("a certificate for another name was accepted")
	}
	if _, err := NewAt("example.com", "example.com:443", nil, nil, nil); err == nil {
		t.Fatal("a name as the address was accepted")
	}
}
