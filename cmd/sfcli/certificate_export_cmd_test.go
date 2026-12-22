// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A certificate that was uploaded cannot be issued again, so a cluster
// backup carries its body (chain and key, still sealed) and `certificate
// export` takes it out of the backup file with no server.
func TestCertificateExportFromAClusterBackup(t *testing.T) {
	n := newCLINode(t)
	t.Setenv("SFC_NONINTERACTIVE", "1")
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "shop.example.com"}, DNSNames: []string{"shop.example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey})
	chain, keyFile := filepath.Join(dir, "chain.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(chain, chainPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	n.run(0, "-y", "--tenant", "", "ingress", "domain", "add", "example.com")
	n.run(0, "-y", "certificate", "import", "--chain", chain, "--key", keyFile)
	// The first body is made by the module step after the record commits.
	list := ""
	for i := 0; i < 100; i++ {
		if list = n.run(0, "certificate", "list"); strings.Contains(list, "linked") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	record := ""
	for _, f := range strings.Fields(list) {
		if len(f) == 16 && strings.Trim(f, "0123456789abcdef") == "" {
			record = f
		}
	}
	if record == "" || !strings.Contains(list, "linked") {
		t.Fatal("the uploaded certificate is not listed with its record id:\n" + list)
	}

	backupKey, backup := filepath.Join(dir, "backup.key"), filepath.Join(dir, "lab.sfcbak")
	n.run(0, "cluster", "backup", "keygen", "--out", backupKey)
	shown := n.run(0, "cluster", "backup", "create", "--out", backup, "--backup-key-file", backupKey, "--id", "backup-cert", "-o", "json")
	if strings.Contains(shown, "PRIVATE") || !strings.Contains(shown, `"CertificatesMissing": 0`) || strings.Contains(shown, `"CertificatesSize": 0,`) {
		t.Fatal("backup summary:\n" + shown)
	}
	out := filepath.Join(dir, "exported")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	n.run(0, "certificate", "export", record[:8], "--backup", backup, "--backup-key-file", backupKey, "--out", out)
	exportedChain, err := os.ReadFile(filepath.Join(out, record+".chain.pem"))
	if err != nil {
		t.Fatal(err)
	}
	exportedKey, err := os.ReadFile(filepath.Join(out, record+".key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(out, record+".key.pem")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("exported key mode", info, err)
	}
	// The pair is the certificate that was uploaded, and it serves.
	if _, err := tls.X509KeyPair(exportedChain, exportedKey); err != nil {
		t.Fatal("the exported pair does not serve:", err)
	}
	if block, _ := pem.Decode(exportedChain); block == nil || string(block.Bytes) != string(der) {
		t.Fatal("the exported chain is not the uploaded one")
	}
	// Nothing is overwritten; an unknown id, a short id and a wrong key fail.
	for name, args := range map[string][]string{
		"again":   {"certificate", "export", record, "--backup", backup, "--backup-key-file", backupKey, "--out", out},
		"unknown": {"certificate", "export", "ffffffffffffffff", "--backup", backup, "--backup-key-file", backupKey, "--out", out},
		"short":   {"certificate", "export", "abcd", "--backup", backup, "--backup-key-file", backupKey, "--out", out},
	} {
		var o, diag bytes.Buffer
		if code := run(args, &o, &diag); code == 0 || diag.Len() == 0 {
			t.Fatalf("%s: exit %d, stderr %q", name, code, diag.String())
		}
	}
	other := filepath.Join(dir, "other.key")
	n.run(0, "cluster", "backup", "keygen", "--out", other)
	n.run(1, "certificate", "export", record, "--backup", backup, "--backup-key-file", other, "--out", filepath.Join(dir, "none"))
}
