// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

func TestSourceEditorDiagnosticsNameTheLine(t *testing.T) {
	store, _ := scriptStore(t, 131)
	for _, c := range []struct {
		name, source string
		line         int
	}{
		{"syntax", "export default async function check(req, probe) {\n  return );\n}\n", 2},
		{"import", "// fine\nimport x from \"sfc:other\";\nexport default async function check() { return { status: \"pass\" }; }\n", 2},
		{"no-default", "export async function check() { return { status: \"pass\" }; }\n", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := []byte(c.source)
			p, d := scriptPolicyInput(root)
			diagnostics, err := store.ValidateSource(context.Background(), d, root, p)
			if err != nil || len(diagnostics) != 1 || !diagnostics[0].Valid() || diagnostics[0].Line != c.line || len(store.entries) != 0 {
				t.Fatal(diagnostics, err)
			}
		})
	}
}

func TestSourceValidationNeverPublishesAndOriginalPagesVerifyEveryByte(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{133}, 32))
	defer clear(key)
	store, err := OpenSources(db, [32]byte{134}, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := append([]byte("export default async function check() { return { status: \"pass\" }; }\n"), []byte(strings.Repeat("// UTF-8 원본\n", 7000))...)
	p, d := scriptPolicyInput(root)
	diagnostics, err := store.ValidateSource(context.Background(), d, root, p)
	if err != nil || len(diagnostics) > 0 || len(store.entries) != 0 {
		t.Fatal("validation published a source fact", diagnostics, err)
	}
	fact, err := store.Stage(context.Background(), d, root, p)
	if err != nil {
		t.Fatal(err)
	}
	var received []byte
	for offset := uint64(0); ; {
		page, err := NewSourcePage(d.Tenant, "editor", 7, offset, fact.Descriptor(), root)
		if err != nil || !page.Valid() {
			t.Fatal(page, err)
		}
		received = append(received, page.Data...)
		if page.Next == 0 {
			break
		}
		offset = page.Next
	}
	if !bytes.Equal(received, root) || sha256.Sum256(received) != fact.Digest {
		t.Fatal("source page changed original bytes")
	}
	for _, offset := range []uint64{1, uint64(len(root)), uint64(len(root)) + 1} {
		if _, err := NewSourcePage(d.Tenant, "editor", 7, offset, d, root); err == nil {
			t.Fatal("foreign/EOF offset", offset)
		}
	}
	corrupt := bytes.Clone(root)
	corrupt[0] ^= 1
	if _, err := NewSourcePage(d.Tenant, "editor", 7, 0, d, corrupt); err == nil {
		t.Fatal("corrupt source accepted")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = store.ValidateSource(canceled, d, root, p); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation lost", err)
	}
}
