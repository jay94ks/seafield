// SPDX-License-Identifier: Apache-2.0

package sealexport

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

// testAAD builds the same bytes as exportbundle.AAD without importing it (the
// 0.1.2.x branch has no exportbundle): the fields are length-prefixed.
func testAAD(kind, oldID string, recipient [32]byte) []byte {
	var b []byte
	for _, f := range [][]byte{[]byte("exportseal-item"), []byte(kind), []byte(oldID), make([]byte, 32), []byte("bundle-1"), recipient[:]} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return b
}

type fakeSource struct {
	values map[string][]byte
	given  [][]byte
}

func (f *fakeSource) Open(kind, oldID string) ([]byte, uint64, error) {
	v, ok := f.values[kind+"/"+oldID]
	if !ok {
		return nil, 0, errors.New("no such item: " + string(f.values["secret-detail"]))
	}
	c := bytes.Clone(v)
	f.given = append(f.given, c)
	return c, uint64(len(v)), nil
}

func newSource() *fakeSource {
	return &fakeSource{values: map[string][]byte{
		"secrets/db":   []byte("hunter2-password"),
		"certs/0a1b":   []byte("-----BEGIN PRIVATE KEY-----KEYBYTES"),
		"secrets/more": []byte("value-3"),
	}}
}

func request(t *testing.T, public [32]byte, ids ...[2]string) Request {
	t.Helper()
	q := Request{Recipient: public}
	for _, id := range ids {
		q.Items = append(q.Items, Item{Kind: id[0], OldID: id[1], AAD: testAAD(id[0], id[1], public)})
	}
	return q
}

func TestSealRoundTripInRequestOrder(t *testing.T) {
	public, private, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	src := newSource()
	q := request(t, public, [2]string{"certs", "0a1b"}, [2]string{"secrets", "db"})
	boxes, err := Seal(q, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 2 || boxes[0].OldID != "0a1b" || boxes[1].OldID != "db" || boxes[0].Kind != "certs" {
		t.Fatalf("boxes out of order: %+v", boxes)
	}
	if boxes[0].OldRevision != uint64(len("-----BEGIN PRIVATE KEY-----KEYBYTES")) || boxes[1].OldRevision != uint64(len("hunter2-password")) {
		t.Fatalf("revisions not carried: %+v", boxes)
	}
	for i, want := range []string{"-----BEGIN PRIVATE KEY-----KEYBYTES", "hunter2-password"} {
		got, err := exportseal.Open(private, q.Items[i].AAD, boxes[i].Box)
		if err != nil || string(got) != want {
			t.Fatalf("box %d did not open to its value: %v", i, err)
		}
		if bytes.Contains(boxes[i].Box, []byte(want)) {
			t.Fatal("plaintext is in the box")
		}
	}
	for _, g := range src.given {
		if !bytes.Equal(g, make([]byte, len(g))) {
			t.Fatal("a plaintext buffer was not cleared")
		}
	}
}

func TestAnotherRecipientCannotOpen(t *testing.T) {
	public, _, _ := exportseal.GenerateKey()
	_, other, _ := exportseal.GenerateKey()
	q := request(t, public, [2]string{"secrets", "db"})
	boxes, err := Seal(q, newSource())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exportseal.Open(other, q.Items[0].AAD, boxes[0].Box); err == nil {
		t.Fatal("a different key opened the box")
	}
}

func TestRefusesAsAWholeNamingOnlyTheOldID(t *testing.T) {
	public, _, _ := exportseal.GenerateKey()
	other, _, _ := exportseal.GenerateKey()
	good := request(t, public, [2]string{"secrets", "db"}, [2]string{"secrets", "missing"})
	wrongRecipient := request(t, public, [2]string{"secrets", "db"})
	wrongRecipient.Items[0].AAD = testAAD("secrets", "db", other)
	wrongItem := request(t, public, [2]string{"secrets", "db"})
	wrongItem.Items[0].AAD = testAAD("secrets", "more", public)
	dup := request(t, public, [2]string{"secrets", "db"}, [2]string{"secrets", "db"})
	badKind := request(t, public, [2]string{"volumes", "db"})
	tooMany := Request{Recipient: public}
	for i := 0; i <= MaxItems; i++ {
		tooMany.Items = append(tooMany.Items, Item{Kind: "secrets", OldID: fmt.Sprint(i), AAD: testAAD("secrets", fmt.Sprint(i), public)})
	}
	for name, q := range map[string]Request{"missing item": good, "AAD for another recipient": wrongRecipient, "AAD for another item": wrongItem, "duplicate": dup, "kind": badKind, "too many": tooMany, "no recipient": {Items: good.Items}, "empty": {Recipient: public}} {
		src := newSource()
		boxes, err := Seal(q, src)
		var r Refusal
		if boxes != nil || !errors.As(err, &r) {
			t.Fatalf("%s: want a refusal and no boxes, got %v %v", name, boxes, err)
		}
		for _, v := range src.values {
			if strings.Contains(err.Error(), string(v)) {
				t.Fatalf("%s: the error carries a value", name)
			}
		}
		if name == "missing item" && r.OldID != "missing" {
			t.Fatalf("refusal names %q", r.OldID)
		}
	}
	// A refusal for a request that reads nothing never opens a value.
	src := newSource()
	Seal(wrongRecipient, src)
	if len(src.given) != 0 {
		t.Fatal("a value was opened for a request that fails its check")
	}
}

func TestFingerprintIsShortAndStable(t *testing.T) {
	public, _, _ := exportseal.GenerateKey()
	if a, b := Fingerprint(public), Fingerprint(public); a != b || len(a) != 32 {
		t.Fatalf("fingerprint %q", a)
	}
}

// The golden vector from exportbundle.AAD (kind secrets, old ID db-password,
// compact Data {"group":"app","name":"db-password"}, bundle-1, recipient
// 0x00..0x1f): the server accepts exactly the real AAD structure and rejects
// the same bytes for another recipient, kind or old ID.
func TestGoldenAADIsAccepted(t *testing.T) {
	golden, err := hex.DecodeString("0000000f6578706f72747365616c2d6974656d00000007736563726574730000000b64622d70617373776f7264000000200ca36181f33deeb1b86a9ace14f59088a12353857e8325054fbbc0a91f3e22be0000000862756e646c652d3100000020000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	var recipient [32]byte
	for i := range recipient {
		recipient[i] = byte(i)
	}
	if !aadNames(golden, "secrets", "db-password", recipient) {
		t.Fatal("the real AAD is not accepted")
	}
	other := recipient
	other[0] = 9
	if aadNames(golden, "secrets", "db-password", other) || aadNames(golden, "certs", "db-password", recipient) || aadNames(golden, "secrets", "db-other", recipient) {
		t.Fatal("the AAD was accepted for another recipient, kind or old ID")
	}
	if aadNames(golden[:len(golden)-1], "secrets", "db-password", recipient) || aadNames(append(bytes.Clone(golden), 0), "secrets", "db-password", recipient) {
		t.Fatal("a truncated or extended AAD was accepted")
	}
}

// A credential verifier is a kind of its own: its old ID is the VerifierRef,
// and a kind that is not one of the three is refused.
func TestCheckAcceptsCredentialKindOnly(t *testing.T) {
	public, _, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ref := "vault/builtin/system/credentials/alice-password@1"
	if err := request(t, public, [2]string{KindCredential, ref}).Check(); err != nil {
		t.Fatal("credential kind refused:", err)
	}
	if err := request(t, public, [2]string{"user-passwords", ref}).Check(); err == nil {
		t.Fatal("an unknown kind accepted")
	}
}
