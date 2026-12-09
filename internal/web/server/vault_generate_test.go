// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Every generator kind makes a value of its shape; a bad option is refused.
func TestSecretGenerators(t *testing.T) {
	no := false
	for _, c := range []struct {
		spec  genSpec
		check func(g generated) bool
	}{
		{genSpec{Kind: "hex"}, func(g generated) bool { return regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(g.Value) }},
		{genSpec{Kind: "hex", Bytes: 4}, func(g generated) bool { return len(g.Value) == 8 }},
		{genSpec{Kind: "string", Length: 40, Alphabet: "digits"}, func(g generated) bool { return regexp.MustCompile(`^[0-9]{40}$`).MatchString(g.Value) }},
		{genSpec{Kind: "password"}, func(g generated) bool { return len(g.Value) == 24 && strings.ContainsAny(g.Value, alphaSym) }},
		{genSpec{Kind: "password", Length: 8, Symbols: &no}, func(g generated) bool { return len(g.Value) == 8 && !strings.ContainsAny(g.Value, alphaSym) }},
		{genSpec{Kind: "aes-key", Bits: 128}, func(g generated) bool {
			b, err := base64.StdEncoding.DecodeString(g.Value)
			return err == nil && len(b) == 16
		}},
		{genSpec{Kind: "chacha20-key"}, func(g generated) bool {
			b, err := base64.StdEncoding.DecodeString(g.Value)
			return err == nil && len(b) == 32
		}},
		{genSpec{Kind: "hmac-key"}, func(g generated) bool {
			b, err := base64.StdEncoding.DecodeString(g.Value)
			return err == nil && len(b) == 32
		}},
		{genSpec{Kind: "uuid"}, func(g generated) bool {
			return regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(g.Value)
		}},
		{genSpec{Kind: "ed25519"}, keyPairOK},
		{genSpec{Kind: "ecdsa", Curve: "p384"}, keyPairOK},
		{genSpec{Kind: "rsa", Bits: 2048}, keyPairOK},
	} {
		g, err := c.spec.generate()
		if err != nil || !c.check(g) {
			t.Fatalf("%+v: %v %q", c.spec, err, g.Value)
		}
	}
	for _, bad := range []genSpec{{Kind: "nope"}, {Kind: "hex", Bytes: 2000}, {Kind: "password", Length: 4}, {Kind: "aes-key", Bits: 100}, {Kind: "ecdsa", Curve: "x"}, {Kind: "rsa", Bits: 1024}, {Kind: "string", Alphabet: "x"}} {
		if _, err := bad.generate(); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
}

func keyPairOK(g generated) bool {
	b, _ := pem.Decode([]byte(g.Value))
	p, _ := pem.Decode([]byte(g.Public))
	if b == nil || p == nil {
		return false
	}
	_, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	_, perr := x509.ParsePKIXPublicKey(p.Bytes)
	return err == nil && perr == nil
}

// A generated value is written like a typed one and shown once: in the
// response of the request that sent it, never again and never stored.
func TestVaultValueGenerated(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	const op = "c1b2c3d4-0000-4000-8000-000000000071"
	body := map[string]any{"opId": op, "path": "db/mysql", "values": map[string]string{"MYSQL_PASSWORD": "typed-pw"}, "generate": map[string]any{"MYSQL_ROOT_PASSWORD": map[string]any{"kind": "password", "length": 32}}}
	code, out := f.do("POST", "/api/v1/t/shop/vault/value", body)
	if opState(t, code, out) != "applied" {
		t.Fatalf("write: %d %v", code, out)
	}
	gen, _ := out["generated"].(map[string]any)
	root, _ := gen["MYSQL_ROOT_PASSWORD"].(map[string]any)
	value, _ := root["value"].(string)
	if len(value) != 32 {
		t.Fatalf("generated: %v", out)
	}
	if got := fake.VaultWriteReceived("shop", vaultWriteID(op)); fmt.Sprint(got) != "[MYSQL_PASSWORD MYSQL_ROOT_PASSWORD]" {
		t.Fatalf("written: %v", got)
	}
	// the same opId again does not send (or show) anything
	_, out = f.do("POST", "/api/v1/t/shop/vault/value", map[string]any{"opId": op, "path": "db/mysql", "keys": []string{"MYSQL_PASSWORD", "MYSQL_ROOT_PASSWORD"}})
	if out["generated"] != nil {
		t.Fatalf("shown twice: %v", out)
	}
	assertNowhere(t, f, value)
	for _, bad := range []map[string]any{
		{"opId": "c1b2c3d4-0000-4000-8000-000000000072", "path": "db/mysql", "values": map[string]string{"A": "x"}, "generate": map[string]any{"A": map[string]any{"kind": "uuid"}}},
		{"opId": "c1b2c3d4-0000-4000-8000-000000000073", "path": "db/mysql", "generate": map[string]any{"A": map[string]any{"kind": "nope"}}},
	} {
		if code, out := f.do("POST", "/api/v1/t/shop/vault/value", bad); code != 400 {
			t.Fatalf("bad %v: %d %v", bad, code, out)
		}
	}
}

// The public half of a generated pair can be read again after the write;
// a later write that does not generate it clears it.
func TestVaultPublicKeys(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	write := func(op string, body map[string]any) map[string]any {
		t.Helper()
		body["opId"], body["path"] = op, "db/mysql"
		code, out := f.do("POST", "/api/v1/t/shop/vault/value", body)
		if opState(t, code, out) != "applied" {
			t.Fatalf("write: %d %v", code, out)
		}
		return out
	}
	out := write("c1b2c3d4-0000-4000-8000-000000000081", map[string]any{"values": map[string]string{"MYSQL_PASSWORD": "x"}, "generate": map[string]any{"SIGNING_KEY": map[string]any{"kind": "ed25519"}}})
	pub := out["generated"].(map[string]any)["SIGNING_KEY"].(map[string]any)["public"].(string)
	code, v := f.do("GET", "/api/v1/t/shop/vault/public?id=mysql", nil)
	k, _ := v["keys"].(map[string]any)["SIGNING_KEY"].(map[string]any)
	if code != 200 || k == nil || k["public"] != pub || k["kind"] != "ed25519" || len(v["keys"].(map[string]any)) != 1 {
		t.Fatalf("public: %d %v", code, v)
	}
	write("c1b2c3d4-0000-4000-8000-000000000082", map[string]any{"values": map[string]string{"SIGNING_KEY": "typed"}})
	if _, v := f.do("GET", "/api/v1/t/shop/vault/public?id=mysql", nil); len(v["keys"].(map[string]any)) != 0 {
		t.Fatalf("after a typed write: %v", v)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/vault/public?id=nope", nil); code != 404 {
		t.Fatalf("unknown: %d %v", code, out)
	}
	bobLogin(t, f)
	if code, out := f.do("GET", "/api/v1/t/shop/vault/public?id=mysql", nil); code != 403 {
		t.Fatalf("bob: %d %v", code, out)
	}
}
