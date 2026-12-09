// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/pem"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/credentials"
)

// user compat refresh: it sends the refresh with the digest of a next one
// it made and kept in FILE.next; on success FILE holds the next one and the
// access token is printed; an exchange without an answer keeps FILE.next so
// the retry sends the same digest; a refusal drops FILE.next and keeps FILE.
func TestUserCompatRefreshKeepsTheNextRefreshUntilItSucceeds(t *testing.T) {
	var status int
	var digests []string
	var presented string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("grant_type") != "refresh_token" {
			w.WriteHeader(400)
			return
		}
		presented = r.PostForm.Get("refresh_token")
		digests = append(digests, r.PostForm.Get("sfc_new_refresh_sha256"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		switch status {
		case 200:
			_, _ = w.Write([]byte(`{"access_token":"eyJ.access.token","token_type":"Bearer","expires_in":3600}`))
		case 400:
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"COMPAT_REFRESH_REUSED"}`))
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "refresh")
	first, _, _ := credentials.NewCompatToken()
	if err := os.WriteFile(file, append(first, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func() (string, error) {
		g := &globals{timeout: 10 * time.Second}
		cmd := userCompatRefreshCommand(g)
		fs := flag.NewFlagSet("refresh", flag.ContinueOnError)
		cmd.Flags(fs)
		if err := fs.Parse([]string{"--registry", strings.TrimPrefix(server.URL, "https://"), "--refresh-file", file, "--ca-file", ca}); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		err := cmd.Run(&cli.Context{Ctx: context.Background(), Out: &out, Err: &errOut, Flags: fs}, fs.Args())
		return out.String(), err
	}

	status = 503
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "again") {
		t.Fatal("outage", err)
	}
	next, err := os.ReadFile(file + ".next")
	if err != nil || presented != string(first) {
		t.Fatal("next refresh not kept", err)
	}
	status = 200
	out, err := run()
	if err != nil || out != "eyJ.access.token\n" || len(digests) != 2 || digests[0] != digests[1] {
		t.Fatal("retry", out, err, digests)
	}
	want, _ := credentials.CompatTokenDigest(bytes.TrimSpace(next))
	now, _ := os.ReadFile(file)
	if digests[1] != want || !bytes.Equal(now, next) {
		t.Fatal("the next refresh did not replace the file")
	}
	if _, err = os.Stat(file + ".next"); !os.IsNotExist(err) {
		t.Fatal("FILE.next left behind", err)
	}

	status = 400
	if _, err = run(); err == nil || !strings.Contains(err.Error(), "COMPAT_REFRESH_REUSED") {
		t.Fatal("refusal", err)
	}
	if kept, _ := os.ReadFile(file); !bytes.Equal(kept, next) {
		t.Fatal("a refusal changed the file")
	}
	if _, err = os.Stat(file + ".next"); !os.IsNotExist(err) {
		t.Fatal("a refused next refresh kept", err)
	}
}
