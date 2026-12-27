// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/releaselist"
)

// testEngineSource is a leader's lib directory with a signed list of it.
func testEngineSource(t *testing.T, version string) (engineSource, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	bin, installed := t.TempDir(), t.TempDir()
	list := releaselist.List{Schema: 1, Kind: "binaries", Version: version, OS: "linux", Arch: "amd64"}
	for _, name := range engineBinaries {
		body := []byte("binary " + name)
		if err := os.WriteFile(filepath.Join(bin, name), body, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		list.Files = append(list.Files, releaselist.File{Name: name, Digest: "sha256:" + hex.EncodeToString(sum[:])})
	}
	writeTestList(t, installed, releaselist.Name(version, "amd64"), list, key)
	return engineSource{bin: bin, version: version, arch: "amd64", list: releaselist.Source{Installed: installed}, trust: clusterapp.TrustKeys(pub)}, key
}

func writeTestList(t *testing.T, dir, name string, list releaselist.List, key ed25519.PrivateKey) {
	t.Helper()
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string][]byte{name: raw, name + ".sig": []byte(hex.EncodeToString(ed25519.Sign(key, raw)) + "\n")} {
		if err := os.WriteFile(filepath.Join(dir, file), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVPSEngineBundleUnpacks(t *testing.T) {
	source, _ := testEngineSource(t, "0.1.2.99")
	bundle, err := source.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	var packed bytes.Buffer
	if err := bundle.writeTo(&packed); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for path, body := range map[string]string{"usr/local/bin/sfcd": "old", "etc/systemd/system/sfcd.service": "old"} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", vpsEngineUnpack(root, "-"))
	cmd.Stdin = &packed
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unpack: %v: %s", err, out)
	}
	for _, name := range engineBinaries {
		b, err := os.ReadFile(filepath.Join(root, "usr/lib/sfc/bin", name))
		if err != nil || string(b) != "binary "+name {
			t.Fatalf("%s: %q %v", name, b, err)
		}
	}
	if link, err := os.Readlink(filepath.Join(root, "usr/bin/sfcd")); err != nil || link != "../lib/sfc/bin/sfcd" {
		t.Fatalf("link %q %v", link, err)
	}
	unit, err := os.ReadFile(filepath.Join(root, "usr/lib/systemd/system/sfed.service"))
	if err != nil || strings.Contains(string(unit), "@LIBDIR@") || !strings.Contains(string(unit), "ExecStart=/usr/lib/sfc/bin/sfed") {
		t.Fatalf("sfed unit: %v", err)
	}
	for _, gone := range []string{"usr/local/bin/sfcd", "etc/systemd/system/sfcd.service"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s stayed: %v", gone, err)
		}
	}
	// The new server holds the list the files were checked against.
	list := releaselist.Source{Installed: filepath.Join(root, "usr/lib/sfc/release")}
	if _, _, err := list.Load(context.Background(), source.trust, "0.1.2.99", "amd64"); err != nil {
		t.Fatal(err)
	}
}

func TestVPSEngineRefusesWhatTheListDoesNotName(t *testing.T) {
	ctx := context.Background()
	source, key := testEngineSource(t, "0.1.2.99")
	refused := func(s engineSource, want string) {
		t.Helper()
		if b, err := s.open(ctx); err == nil {
			b.Close()
			t.Fatal("accepted")
		} else if !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
	other := source
	other.version = "0.1.2.100"
	refused(other, "no release list")
	// A validly signed list of an older release under this release's name.
	old, err := os.ReadFile(filepath.Join(source.list.Installed, releaselist.Name("0.1.2.99", "amd64")))
	if err != nil {
		t.Fatal(err)
	}
	sig := hex.EncodeToString(ed25519.Sign(key, old))
	for file, body := range map[string][]byte{releaselist.Name("0.1.2.100", "amd64"): old, releaselist.Name("0.1.2.100", "amd64") + ".sig": []byte(sig)} {
		if err := os.WriteFile(filepath.Join(source.list.Installed, file), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	refused(other, "is for 0.1.2.99/amd64")
	stranger := source
	pub, _, _ := ed25519.GenerateKey(nil)
	stranger.trust = clusterapp.TrustKeys(pub)
	refused(stranger, "not signed")
	if err := os.WriteFile(filepath.Join(source.bin, "runc"), []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	refused(source, "runc on this leader is not")
	if err := os.Remove(filepath.Join(source.bin, "sfed")); err != nil {
		t.Fatal(err)
	}
	refused(source, "no sfed")
}

type engineShell struct {
	packaged, arch string
	got            int64
}

func (s *engineShell) Run(_ context.Context, command string, stdin io.Reader) ([]byte, error) {
	switch {
	case command == vpsPackagedCommand:
		return []byte(s.packaged), nil
	case command == "uname -m":
		return []byte(s.arch + "\n"), nil
	}
	n, err := io.Copy(io.Discard, stdin)
	s.got = n
	return nil, err
}

func (s *engineShell) Close() error { return nil }

func TestVPSSSHEngine(t *testing.T) {
	source, _ := testEngineSource(t, "0.1.2.99")
	ok := &engineShell{arch: "x86_64"}
	if err := vpsSSHEngine(context.Background(), ok, source); err != nil || ok.got == 0 {
		t.Fatalf("%v, %d bytes", err, ok.got)
	}
	for _, sh := range []*engineShell{{arch: "aarch64"}, {arch: "x86_64", packaged: "install ok installed"}} {
		if err := vpsSSHEngine(context.Background(), sh, source); !errors.Is(err, errVPSNoEngine) || sh.got != 0 {
			t.Fatalf("%v", err)
		}
	}
}

// The install script's choice: only the marked 404 ends the wait, and a
// packaged server says so before anything is fetched.
func TestVPSInstallScriptEngineChoice(t *testing.T) {
	script := fmt.Sprintf(vpsInstallScript, "h.example", "edge-1")
	start := strings.Index(script, "engine=\n")
	end := strings.Index(script, `if [ -n "$engine" ]; then`)
	if start < 0 || end < start {
		t.Fatal("script shape")
	}
	// curl is a stub that answers from a list, one line per call.
	run := func(packaged bool, answers ...string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		status := ""
		if packaged {
			status = "install ok installed"
		}
		stubs := map[string]string{
			"dpkg-query": "#!/bin/sh\nprintf '%s' '" + status + "'\n",
			"sleep":      "#!/bin/sh\n",
			"curl": "#!/bin/sh\nfor a; do url=$a; done\necho \"$url\" >> " + dir + "/urls\n" +
				"read code mark < " + dir + "/answers; sed -i 1d " + dir + "/answers\n" +
				"printf 'HTTP/1.1 %s\\n%s\\n' \"$code\" \"$mark\" > " + dir + "/h\nprintf %s \"$code\"\n",
		}
		for name, body := range stubs {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "answers"), []byte(strings.Join(answers, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		part := strings.NewReplacer("/var/lib/sfc-engine.tgz", dir+"/e.tgz", "/tmp/engine.h", dir+"/h").Replace(script[start:end])
		cmd := exec.Command("sh", "-c", "set -eu; NAME=edge-1; BASE=https://h; "+part+`echo "engine=$engine"`)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		urls, err := os.ReadFile(filepath.Join(dir, "urls"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out)), strings.TrimSpace(string(urls))
	}
	if out, urls := run(false, "404", "503", "200"); out != "engine=yes" || strings.Count(urls, "\n") != 2 || strings.Contains(urls, "skip") {
		t.Fatal(out, urls)
	}
	if out, urls := run(true, "404 "+vpsNoEngineHeader+": 1"); out != "engine=" || !strings.HasSuffix(urls, "&skip=packaged") {
		t.Fatal(out, urls)
	}
}
