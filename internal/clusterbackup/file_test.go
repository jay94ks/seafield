// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"testing"

	"github.com/jay94ks/seafield/internal/config"
)

func testContents(t *testing.T, size uint64) (Contents, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var voter [32]byte
	copy(voter[:], pub)
	master := bytes.Repeat([]byte{7}, 32)
	m := Manifest{Schema: 1, Cluster: [32]byte{1}, Version: "0.1.0", Operation: "backup-1", User: "admin", CreatedAt: 5,
		RaftIndex: 10, Term: 2, Index: 4, SnapshotSize: size, SnapshotDigest: [32]byte{2}, StateDigest: [32]byte{3},
		Members: []Member{{ID: "node-0", Key: voter, Voter: true}}, Voter: "node-0", VoterKey: voter, MasterCheck: MasterCheck([32]byte{1}, master),
		Admin: [32]byte{4}, TrustRoot: voter, Genesis: config.Peer{ID: "node-0", Key: "aa", Endpoint: "127.0.0.1:7000", Voter: true}}
	sig, err := Sign(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	return Contents{Manifest: m, Signature: sig, Master: master}, priv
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
	if err != nil || !bytes.Equal(body, snapshot) || !bytes.Equal(got.Master, c.Master) || VerifySignature(got.Manifest, got.Signature) != nil {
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

func TestSealedMasterOpensOnlyForItsRecipientAndOperation(t *testing.T) {
	r, _ := NewRecipient()
	other, _ := NewRecipient()
	master := bytes.Repeat([]byte{4}, 32)
	s, err := SealMaster(r.Public(), [32]byte{1}, "backup-1", master)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Open([32]byte{1}, "backup-1", s); err != nil || !bytes.Equal(got, master) {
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
	gotSnapshot, gotSection, err := Sections(opened.Manifest, body)
	if err != nil || !bytes.Equal(gotSnapshot, snapshot) || !bytes.Equal(gotSection, section) || opened.Manifest.CertificatesMissing != 2 {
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
	if _, _, err := Sections(wrong, again); !errors.Is(err, ErrBackup) {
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
	if s, sec, err := Sections(opened2.Manifest, body2); err != nil || !bytes.Equal(s, snapshot) || len(sec) != 0 {
		t.Fatal("a backup without certificates", err)
	}
}
