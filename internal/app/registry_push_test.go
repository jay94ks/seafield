// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net"
	"net/http/httptest"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestRegistryPusherChecksTheGrantBeforeEveryStep(t *testing.T) {
	server := httptest.NewTLSServer(registry.New())
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	logins, revoked := 0, false
	login := func(context.Context) (api.RegistryCredential, error) {
		logins++
		if revoked {
			return api.RegistryCredential{}, sfcp.ErrAdmission
		}
		return api.RegistryCredential{Credential: []byte("grant")}, nil
	}
	client, err := registryclient.NewRenewingAt("example.com:"+port, server.Listener.Addr().String(), []byte("alice"), ca, func() ([]byte, error) {
		c, err := login(context.Background())
		return c.Credential, err
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &registryPusher{client: client, repository: "team/app", login: login}
	defer p.Close()
	ctx := context.Background()
	blob := bytes.Repeat([]byte("x"), 70000)
	sum := sha256.Sum256(blob)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if err = p.PutBlob(ctx, digest, int64(len(blob)), bytes.NewReader(blob)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := p.Have(ctx, digest); err != nil || !ok {
		t.Fatal("pushed blob not found", ok, err)
	}
	before := logins
	revoked = true
	if _, _, err = p.Have(ctx, digest); !errors.Is(err, sfcp.ErrAdmission) {
		t.Fatal("revoked grant still allowed a step", err)
	}
	if logins == before {
		t.Fatal("grant not checked before the step")
	}
}
