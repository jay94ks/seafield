// SPDX-License-Identifier: Apache-2.0

package releaselist

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type key struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func (k key) Verify(message, sig []byte) bool { return ed25519.Verify(k.pub, message, sig) }

func (k key) signed(t *testing.T, v string) Raw {
	t.Helper()
	b, err := json.Marshal(List{Schema: 1, Kind: "binaries", Version: v, OS: "linux", Arch: "amd64", Files: []File{{Name: "sfcd", Digest: "sha256:00"}}})
	if err != nil {
		t.Fatal(err)
	}
	return Raw{List: b, Sig: []byte(hex.EncodeToString(ed25519.Sign(k.priv, b)) + "\n")}
}

func newKey(t *testing.T) key {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key{pub, priv}
}

func TestParseRefuses(t *testing.T) {
	k := newKey(t)
	good := k.signed(t, "0.1.2.99")
	if l, err := Parse(good, k, "0.1.2.99", "amd64"); err != nil || l.Digest("sfcd") != "sha256:00" || l.Digest("sfed") != "" {
		t.Fatal(l, err)
	}
	changed := Raw{List: append([]byte(nil), good.List...), Sig: good.Sig}
	changed.List = []byte(strings.Replace(string(changed.List), "sha256:00", "sha256:11", 1))
	for name, c := range map[string]struct {
		raw     Raw
		v, arch string
	}{
		"older release": {k.signed(t, "0.1.2.98"), "0.1.2.99", "amd64"},
		"other arch":    {good, "0.1.2.99", "arm64"},
		"changed list":  {changed, "0.1.2.99", "amd64"},
		"other key":     {newKey(t).signed(t, "0.1.2.99"), "0.1.2.99", "amd64"},
		"bad signature": {Raw{List: good.List, Sig: []byte("zz")}, "0.1.2.99", "amd64"},
	} {
		if _, err := Parse(c.raw, k, c.v, c.arch); err == nil {
			t.Fatal("accepted", name)
		}
	}
}

// A wrong list on disk does not stop the download, and the downloaded one is
// kept.
func TestLoadFallsBackToTheRelease(t *testing.T) {
	k := newKey(t)
	name := Name("0.1.2.99", "amd64")
	good := k.signed(t, "0.1.2.99")
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		switch r.URL.Path {
		case "/v0.1.2.99/" + name:
			_, _ = w.Write(good.List)
		case "/v0.1.2.99/" + name + ".sig":
			_, _ = w.Write(good.Sig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	installed, cache := t.TempDir(), t.TempDir()
	stale := k.signed(t, "0.1.2.98")
	for file, body := range map[string][]byte{name: stale.List, name + ".sig": stale.Sig} {
		if err := os.WriteFile(filepath.Join(installed, file), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := Source{Installed: installed, Cache: cache, Base: srv.URL + "/"}
	for range 2 {
		if l, _, err := s.Load(context.Background(), k, "0.1.2.99", "amd64"); err != nil || l.Version != "0.1.2.99" {
			t.Fatal(l, err)
		}
	}
	if asked != 2 {
		t.Fatal("the second read did not use the kept list", asked)
	}
	s.Base, s.Cache = "", t.TempDir()
	if _, _, err := s.Load(context.Background(), k, "0.1.2.99", "amd64"); err == nil || !strings.Contains(err.Error(), "is for 0.1.2.98") {
		t.Fatal(err)
	}
	if _, _, err := s.Load(context.Background(), k, "0.1.0-dev", "amd64"); err == nil {
		t.Fatal("a development build has no list")
	}
}
