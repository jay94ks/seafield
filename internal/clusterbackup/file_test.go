// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/config"
)

func testContents(t *testing.T, size uint64) (Contents, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var voter [32]byte
	copy(voter[:], pub)
	m := Manifest{Schema: 1, Cluster: [32]byte{1}, Version: "0.1.0", Operation: "backup-1", User: "admin", CreatedAt: 5,
		RaftIndex: 10, Term: 2, Index: 4, SnapshotSize: size, SnapshotDigest: [32]byte{2}, StateDigest: [32]byte{3},
		Members: []Member{{ID: "node-0", Key: voter, Voter: true}}, Voter: "node-0", VoterKey: voter,
		Admin: [32]byte{4}, TrustRoot: voter, Genesis: config.Peer{ID: "node-0", Key: "aa", Endpoint: "127.0.0.1:7000", Voter: true}}
	sig, err := Sign(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	return Contents{Manifest: m, Signature: sig, RecipientKey: make([]byte, 32)}, priv
}

func roundTrip(t *testing.T, key Key, c Contents, snapshot []byte) []byte {
	t.Helper()
	var file bytes.Buffer
	if err := Write(&file, key, c, bytes.NewReader(snapshot)); err != nil {
		t.Fatal(err)
	}
	got, r, err := Open(bytes.NewReader(file.Bytes()), key)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(body, snapshot) || VerifySignature(got.Manifest, got.Signature) != nil {
		t.Fatalf("round trip: %v", err)
	}
	return file.Bytes()
}

// Every snapshot size round-trips, including ones that end exactly on a
// chunk boundary.
func TestFileRoundTripsAcrossChunkBoundaries(t *testing.T) {
	key, _ := KeyFromFile(bytes.Repeat([]byte{9}, 32))
	c, _ := testContents(t, 1)
	raw, _ := c.Manifest.encode()
	prefix := 8 + len(raw) + 64 + 32
	for _, size := range []int{1, 100, chunkSize - prefix, chunkSize - prefix + 1, 2*chunkSize - prefix, 3*chunkSize + 17} {
		c, _ := testContents(t, uint64(size))
		snapshot := make([]byte, size)
		_, _ = rand.Read(snapshot)
		roundTrip(t, key, c, snapshot)
	}
}

func TestFileRejectsWrongKeyDamageAndTruncation(t *testing.T) {
	key, _ := KeyFromFile([]byte("0909090909090909090909090909090909090909090909090909090909090909\n"))
	c, _ := testContents(t, 3*chunkSize)
	snapshot := bytes.Repeat([]byte{5}, 3*chunkSize)
	file := roundTrip(t, key, c, snapshot)
	read := func(b []byte, k Key) error {
		_, r, err := Open(bytes.NewReader(b), k)
		if err != nil {
			return err
		}
		_, err = io.ReadAll(r)
		return err
	}
	other, _ := KeyFromFile(bytes.Repeat([]byte{8}, 32))
	password, _ := KeyFromPassword([]byte("correct horse"))
	damaged := bytes.Clone(file)
	damaged[len(damaged)/2] ^= 1
	header := bytes.Clone(file)
	header[20] ^= 1
	for name, err := range map[string]error{
		"other key":      read(file, other),
		"password key":   read(file, password),
		"damaged body":   read(damaged, key),
		"damaged header": read(header, key),
		"cut chunk":      read(file[:len(file)-1], key),
		"dropped chunk":  read(file[:len(file)-(4+16+chunkSize)], key),
		"trailing bytes": read(append(bytes.Clone(file), 0), key),
		"empty file":     read(nil, key),
		"header only":    read(file[:headerSize], key),
	} {
		if !errors.Is(err, ErrBackup) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPasswordKeyRoundTrips(t *testing.T) {
	key, err := KeyFromPassword([]byte("correct horse battery"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := testContents(t, 10)
	file := roundTrip(t, key, c, bytes.Repeat([]byte{1}, 10))
	wrong, _ := KeyFromPassword([]byte("correct horse battery!"))
	if _, _, err := Open(bytes.NewReader(file), wrong); !errors.Is(err, ErrBackup) {
		t.Fatal(err)
	}
	if _, err := KeyFromPassword([]byte("short")); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestManifestSignatureCoversEveryField(t *testing.T) {
	c, _ := testContents(t, 10)
	m := c.Manifest
	m.RaftIndex++
	if VerifySignature(m, c.Signature) == nil {
		t.Fatal("changed manifest verified")
	}
	m = c.Manifest
	m.Admin[0]++
	if VerifySignature(m, c.Signature) == nil {
		t.Fatal("changed administrator key verified")
	}
	m = c.Manifest
	m.Voter = "node-1"
	if m.Valid() {
		t.Fatal("manifest whose signer is not a listed voter is valid")
	}
}

func TestSealedKeyOpensOnlyForItsRecipientAndOperation(t *testing.T) {
	r, _ := NewRecipient()
	other, _ := NewRecipient()
	key := bytes.Repeat([]byte{4}, 32)
	s, err := SealKey(r.Public(), [32]byte{1}, "backup-1", key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Open([32]byte{1}, "backup-1", s); err != nil || !bytes.Equal(got, key) {
		t.Fatal(err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"other recipient": func() ([]byte, error) { return other.Open([32]byte{1}, "backup-1", s) },
		"other operation": func() ([]byte, error) { return r.Open([32]byte{1}, "backup-2", s) },
		"other cluster":   func() ([]byte, error) { return r.Open([32]byte{2}, "backup-1", s) },
	} {
		if _, err := open(); err == nil {
			t.Fatal(name, "opened")
		}
	}
}

// The certificate section follows the snapshot: the file round-trips both,
// Sections hands them back checked, and a section that is cut, changed or
// not the one the manifest states is refused.
func TestFileCarriesTheCertificateSection(t *testing.T) {
	key, _ := KeyFromFile(bytes.Repeat([]byte{9}, 32))
	snapshot := bytes.Repeat([]byte{5}, 3000)
	section := bytes.Repeat([]byte{6}, 2*chunkSize+5)
	c, priv := testContents(t, uint64(len(snapshot)))
	c.Manifest.SnapshotDigest = sha256.Sum256(snapshot)
	c.Manifest.CertificatesSize = uint64(len(section))
	c.Manifest.CertificatesDigest = sha256.Sum256(section)
	c.Manifest.CertificatesMissing = 2
	var err error
	if c.Signature, err = Sign(c.Manifest, priv); err != nil {
		t.Fatal(err)
	}
	if !c.Manifest.Valid() {
		t.Fatal("manifest with a certificate section is not valid")
	}
	var file bytes.Buffer
	if err := Write(&file, key, c, io.MultiReader(bytes.NewReader(snapshot), bytes.NewReader(section))); err != nil {
		t.Fatal(err)
	}
	opened, body, err := Open(bytes.NewReader(file.Bytes()), key)
	if err != nil {
		t.Fatal(err)
	}
	gotSnapshot, gotSection, gotSecrets, err := Sections(opened.Manifest, body)
	if err != nil || !bytes.Equal(gotSnapshot, snapshot) || !bytes.Equal(gotSection, section) || len(gotSecrets) != 0 || opened.Manifest.CertificatesMissing != 2 {
		t.Fatal("sections", err)
	}
	// A writer that supplies less or more than the manifest states fails.
	for name, data := range map[string][]byte{"short": append(bytes.Clone(snapshot), section[:10]...), "long": append(append(bytes.Clone(snapshot), section...), 1)} {
		if err := Write(io.Discard, key, c, bytes.NewReader(data)); !errors.Is(err, ErrBackup) {
			t.Fatal(name, err)
		}
	}
	// A manifest that states a section without its digest, or a digest without a section, is not valid.
	bad := c.Manifest
	bad.CertificatesDigest = [32]byte{}
	if bad.Valid() {
		t.Fatal("a section without a digest is valid")
	}
	bad = c.Manifest
	bad.CertificatesSize = 0
	if bad.Valid() {
		t.Fatal("a digest without a section is valid")
	}
	// A section that is not the one stated is refused by Sections.
	wrong := c.Manifest
	wrong.CertificatesDigest[0] ^= 1
	_, again, _ := Open(bytes.NewReader(file.Bytes()), key)
	if _, _, _, err := Sections(wrong, again); !errors.Is(err, ErrBackup) {
		t.Fatal("a section with another digest was accepted", err)
	}
	// A backup without certificates is still a backup.
	plain, plainPriv := testContents(t, uint64(len(snapshot)))
	plain.Manifest.SnapshotDigest = sha256.Sum256(snapshot)
	plain.Signature, _ = Sign(plain.Manifest, plainPriv)
	var file2 bytes.Buffer
	if err := Write(&file2, key, plain, bytes.NewReader(snapshot)); err != nil {
		t.Fatal(err)
	}
	opened2, body2, err := Open(bytes.NewReader(file2.Bytes()), key)
	if err != nil {
		t.Fatal(err)
	}
	if s, sec, secrets, err := Sections(opened2.Manifest, body2); err != nil || !bytes.Equal(s, snapshot) || len(sec) != 0 || len(secrets) != 0 {
		t.Fatal("a backup without certificates", err)
	}
}

// The secret-items section follows the certificates: Sections hands all three
// back checked, the manifest names what is missing by kind, and a section that
// is not the stated one is refused.
func TestFileCarriesTheSecretItemsSection(t *testing.T) {
	key, _ := KeyFromFile(bytes.Repeat([]byte{9}, 32))
	snapshot := bytes.Repeat([]byte{5}, 3000)
	certs := bytes.Repeat([]byte{6}, 100)
	secrets := bytes.Repeat([]byte{7}, chunkSize+9)
	c, priv := testContents(t, uint64(len(snapshot)))
	c.Manifest.SnapshotDigest = sha256.Sum256(snapshot)
	c.Manifest.CertificatesSize, c.Manifest.CertificatesDigest = uint64(len(certs)), sha256.Sum256(certs)
	c.Manifest.SecretsSize, c.Manifest.SecretsDigest = uint64(len(secrets)), sha256.Sum256(secrets)
	c.Manifest.SecretsMissing = []SecretsMissing{{Kind: "vault-value", Count: 2}, {Kind: "cert-key", Count: 1}}
	var err error
	if c.Signature, err = Sign(c.Manifest, priv); err != nil {
		t.Fatal(err)
	}
	if !c.Manifest.Valid() {
		t.Fatal("manifest with a secret-items section is not valid")
	}
	body := func() io.Reader {
		return io.MultiReader(bytes.NewReader(snapshot), bytes.NewReader(certs), bytes.NewReader(secrets))
	}
	rec, err := NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	c.RecipientKey = rec.KeptKey(c.Manifest)
	var file bytes.Buffer
	if err := Write(&file, key, c, body()); err != nil {
		t.Fatal(err)
	}
	opened, rest, err := Open(bytes.NewReader(file.Bytes()), key)
	if err != nil {
		t.Fatal(err)
	}
	s, cs, ss, err := Sections(opened.Manifest, rest)
	if err != nil || !bytes.Equal(s, snapshot) || !bytes.Equal(cs, certs) || !bytes.Equal(ss, secrets) || len(opened.Manifest.SecretsMissing) != 2 {
		t.Fatal("sections", err)
	}
	if kept, err := RecipientFromPrivate(opened.RecipientKey); err != nil || kept.Public() != rec.Public() {
		t.Fatal("the file did not keep the recipient", err)
	}
	// A key with items, or none without, is not a backup.
	for name, key := range map[string][]byte{"none with items": make([]byte, 32), "wrong size": {1}} {
		bad := c
		bad.RecipientKey = key
		if err := Write(io.Discard, key0(t), bad, body()); !errors.Is(err, ErrBackup) {
			t.Fatal(name, err)
		}
	}
	// The manifest's signature covers the missing counts.
	changed := c.Manifest
	changed.SecretsMissing = []SecretsMissing{{Kind: "vault-value", Count: 1}, {Kind: "cert-key", Count: 1}}
	if VerifySignature(changed, c.Signature) == nil {
		t.Fatal("the missing counts are not signed")
	}
	// Less or more than the manifest states fails.
	for name, data := range map[string][]byte{"short": append(append(bytes.Clone(snapshot), certs...), secrets[:10]...), "long": append(append(append(bytes.Clone(snapshot), certs...), secrets...), 1)} {
		if err := Write(io.Discard, key, c, bytes.NewReader(data)); !errors.Is(err, ErrBackup) {
			t.Fatal(name, err)
		}
	}
	// A size without a digest, a digest without a size, a repeated or empty kind.
	for name, edit := range map[string]func(*Manifest){
		"no digest":  func(m *Manifest) { m.SecretsDigest = [32]byte{} },
		"no size":    func(m *Manifest) { m.SecretsSize = 0 },
		"repeat":     func(m *Manifest) { m.SecretsMissing = []SecretsMissing{{"a", 1}, {"a", 2}} },
		"zero count": func(m *Manifest) { m.SecretsMissing = []SecretsMissing{{"a", 0}} },
		"too big":    func(m *Manifest) { m.SecretsSize = MaxSecretsSize + 1 },
	} {
		bad := c.Manifest
		edit(&bad)
		if bad.Valid() {
			t.Fatal(name, "is valid")
		}
	}
	// A section that is not the stated one is refused by Sections.
	wrong := c.Manifest
	wrong.SecretsDigest[0] ^= 1
	_, again, _ := Open(bytes.NewReader(file.Bytes()), key)
	if _, _, _, err := Sections(wrong, again); !errors.Is(err, ErrBackup) {
		t.Fatal("a secret section with another digest was accepted", err)
	}
}

func key0(t *testing.T) Key {
	t.Helper()
	k, err := KeyFromFile(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A file of the older format (header version 1) is named as one, not as a wrong
// key or damage, by Open, Verify and OpenFailure.
func TestOlderFormatFileIsNamedAsOlder(t *testing.T) {
	key := key0(t)
	snapshot := bytes.Repeat([]byte{5}, 3000)
	c, _ := testContents(t, uint64(len(snapshot)))
	c.Manifest.SnapshotDigest = sha256.Sum256(snapshot)
	var file bytes.Buffer
	if err := Write(&file, key, c, bytes.NewReader(snapshot)); err != nil {
		t.Fatal(err)
	}
	old := bytes.Clone(file.Bytes())
	old[4] = 1 // the header's version
	if _, _, err := Open(bytes.NewReader(old), key); !errors.Is(err, ErrOldBackup) || !errors.Is(err, ErrBackup) {
		t.Fatal("an older file was not named as one", err)
	}
	if _, err := Verify(bytes.NewReader(old), key); !errors.Is(err, ErrOldBackup) {
		t.Fatal("verify did not name an older file", err)
	}
	if _, err := Verify(bytes.NewReader(old), key); OldVersion(err) != 1 {
		t.Fatal("the older version is not told", err)
	}
	if msg := OpenFailure(ErrOldBackup).Error(); !strings.Contains(msg, "older version") || strings.Contains(msg, "wrong backup key") {
		t.Fatal(msg)
	}
	if msg := OpenFailure(oldError{1}).Error(); !strings.Contains(msg, "0.1.x") || !strings.Contains(msg, "export the old cluster") {
		t.Fatal(msg)
	}
	// A format 2 file carried the cluster master. It is never opened, quietly or
	// otherwise, and its reason says which build can restore it.
	two := bytes.Clone(file.Bytes())
	two[4] = 2
	_, _, err := Open(bytes.NewReader(two), key)
	if !errors.Is(err, ErrOldBackup) || OldVersion(err) != 2 {
		t.Fatal("a format 2 file was not refused as such", err)
	}
	if _, err = Verify(bytes.NewReader(two), key); OldVersion(err) != 2 {
		t.Fatal("verify opened a format 2 file", err)
	}
	if msg := OpenFailure(err).Error(); !strings.Contains(msg, "format 2") || !strings.Contains(msg, "development build") || !strings.Contains(msg, "cluster master") || strings.Contains(msg, "wrong backup key") {
		t.Fatal("the format 2 reason does not say which build restores it:", msg)
	}
	if msg := OpenFailure(ErrBackup).Error(); !strings.Contains(msg, "wrong backup key") {
		t.Fatal(msg)
	}
	// The sealed volume packages share the header and stay at version 1; a
	// package at version 2 or a backup at version 1 is not read as the other.
	if b := (header{kdf: kdfSealed}).encode(); b[4] != 1 {
		t.Fatal("a sealed package header changed its version")
	}
	if _, err := decodeHeader((header{kdf: kdfSealed}).encode()); err != nil {
		t.Fatal(err)
	}
	pkg := (header{kdf: kdfSealed}).encode()
	pkg[4] = 2
	if _, err := decodeHeader(pkg); !errors.Is(err, ErrBackup) || errors.Is(err, ErrOldBackup) {
		t.Fatal("a package at the backup version was read", err)
	}
	future := bytes.Clone(file.Bytes())
	future[4] = 9
	if _, _, err := Open(bytes.NewReader(future), key); errors.Is(err, ErrOldBackup) || !errors.Is(err, ErrBackup) {
		t.Fatal("an unknown version was taken as an older one", err)
	}
}
