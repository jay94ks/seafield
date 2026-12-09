// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func TestCompatFlags(t *testing.T) {
	for v, want := range map[string]int64{"90d": 90 * 86400, "12h": 12 * 3600, "30m": 1800} {
		if got, err := parseExpires(v); err != nil || got != want {
			t.Fatal(v, got, err)
		}
	}
	for _, v := range []string{"0d", "-1d", "10s", "soon"} {
		if _, err := parseExpires(v); err == nil {
			t.Fatal("accepted", v)
		}
	}
	if p, err := compatPurposes("s3,registry"); err != nil || len(p) != 2 || p[0] != "registry" {
		t.Fatal(p, err)
	}
	for _, v := range []string{"", "ftp", "registry,registry", "*,s3"} {
		if _, err := compatPurposes(v); err == nil {
			t.Fatal("accepted", v)
		}
	}
}

func TestCompatIDReplacesTheOneCoveringThePurpose(t *testing.T) {
	u := access.PublicUser{Credentials: []access.PublicCredential{{ID: "key", Method: access.PrivateKey}, {ID: "docker", Method: access.CompatPassword, Purposes: []string{"registry"}}}}
	if id, err := compatID(u, []string{"registry"}); err != nil || id != "docker" {
		t.Fatal(id, err)
	}
	if id, err := compatID(u, []string{"s3"}); err != nil || id != "compat-s3" {
		t.Fatal(id, err)
	}
	u.Credentials = append(u.Credentials, access.PublicCredential{ID: "files", Method: access.CompatPassword, Purposes: []string{"s3"}})
	if _, err := compatID(u, []string{"*"}); err == nil {
		t.Fatal("one password over two")
	}
}
