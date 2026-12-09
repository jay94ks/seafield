// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/random"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "release.key")
	if err := keygen([]string{"-out", key}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(key); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("private key mode", err)
	}
	if err := keygen([]string{"-out", key}); err == nil {
		t.Fatal("keygen overwrote a key")
	}
	bundle := filepath.Join(dir, "images", "anything")
	p, err := layout.Write(bundle, empty.Index)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := random.Image(128, 1)
	if err = p.AppendImage(img); err != nil {
		t.Fatal(err)
	}
	if err = sign([]string{"-key", key, "-app", "web", "-version", "0.9.1", "-bundle", bundle}); err != nil {
		t.Fatal(err)
	}
	if err = verify([]string{"-pub", filepath.Join(dir, "release.pub"), "-app", "web", "-bundle", bundle}); err != nil {
		t.Fatal(err)
	}
	seed, _ := os.ReadFile(key)
	t.Setenv("TEST_RELEASE_KEY", string(seed))
	if err = sign([]string{"-key-env", "TEST_RELEASE_KEY", "-app", "web", "-version", "0.9.2", "-bundle", bundle}); err != nil {
		t.Fatal("sign from the environment", err)
	}
	if err = verify([]string{"-builtin", "-app", "web", "-bundle", bundle}); err == nil {
		t.Fatal("a key sfcd does not build in verified")
	}
	if err = p.AppendImage(img); err != nil {
		t.Fatal(err)
	}
	if err = sign([]string{"-key", key, "-app", "web", "-version", "0.9.1", "-bundle", bundle}); err == nil {
		t.Fatal("signed a bundle with two manifests")
	}
}

func TestSignFileVerifyFile(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "release.key")
	if err := keygen([]string{"-out", key}); err != nil {
		t.Fatal(err)
	}
	sums := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(sums, []byte("00  sfcd_0.1.0_amd64.deb\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := signFile([]string{"-key", key, "-file", sums}); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(dir, "release.pub")
	if err := verifyFile([]string{"-pub", pub, "-file", sums}); err != nil {
		t.Fatal(err)
	}
	if err := verifyFile([]string{"-builtin", "-file", sums}); err == nil {
		t.Fatal("a key sfcd does not build in verified")
	}
	if err := os.WriteFile(sums, []byte("11  sfcd_0.1.0_amd64.deb\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyFile([]string{"-pub", pub, "-file", sums}); err == nil {
		t.Fatal("a changed SHA256SUMS verified")
	}
}

func TestBinariesVerifyBinaries(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "release.key")
	if err := keygen([]string{"-out", key}); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(dir, "release.pub")
	build := filepath.Join(dir, "bin")
	lib := filepath.Join(dir, "lib")
	usr := filepath.Join(dir, "usr")
	for _, d := range []string{build, lib, usr} {
		if err := os.Mkdir(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(build, "sfcd"), "sfcd")
	write(filepath.Join(build, "sfcli"), "sfcli")
	write(filepath.Join(build, "runc"), "runc")
	manifest := filepath.Join(dir, "sfc-binaries_v0.1.0_linux_amd64.json")
	if err := binaries([]string{"-version", "v0.1.0", "-arch", "amd64", "-dir", build, "-out", manifest}); err != nil {
		t.Fatal(err)
	}
	if err := signFile([]string{"-key", key, "-file", manifest}); err != nil {
		t.Fatal(err)
	}
	// The installed layout: sfcli in bin, the rest in lib/sfc/bin.
	write(filepath.Join(lib, "sfcd"), "sfcd")
	write(filepath.Join(lib, "runc"), "runc")
	write(filepath.Join(usr, "sfcli"), "sfcli")
	dirs := lib + "," + usr
	if err := verifyBinaries([]string{"-pub", pub, "-manifest", manifest, "-dir", dirs}); err != nil {
		t.Fatal(err)
	}
	if err := verifyBinaries([]string{"-builtin", "-manifest", manifest, "-dir", dirs}); err == nil {
		t.Fatal("a key sfcd does not build in verified")
	}
	write(filepath.Join(lib, "runc"), "other runc")
	if err := verifyBinaries([]string{"-pub", pub, "-manifest", manifest, "-dir", dirs}); err == nil {
		t.Fatal("a changed binary verified")
	}
	write(filepath.Join(lib, "runc"), "runc")
	if err := os.Remove(filepath.Join(usr, "sfcli")); err != nil {
		t.Fatal(err)
	}
	if err := verifyBinaries([]string{"-pub", pub, "-manifest", manifest, "-dir", dirs}); err == nil {
		t.Fatal("a missing binary verified")
	}
	b, _ := os.ReadFile(manifest)
	write(manifest, string(b)+" ")
	if err := verifyBinaries([]string{"-pub", pub, "-manifest", manifest, "-dir", dirs}); err == nil {
		t.Fatal("a changed manifest verified")
	}
}
