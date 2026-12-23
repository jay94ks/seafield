// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// The memo returns what DecodeInventory returns for the same bytes, and a
// refused form is refused every time (never cached).
func TestInventoryDecodeMemoMatchesDecode(t *testing.T) {
	inv, err := deployment.NewInventory([32]byte{7}, "tenant", "app", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := decodeInventoryOnce("tenant/app", raw)
		if err != nil {
			t.Fatal(err)
		}
		again, err := got.Encode()
		if err != nil || !bytes.Equal(again, raw) {
			t.Fatal("memo changed the inventory", err)
		}
	}
	bad := append([]byte(" "), raw...)
	for range 2 {
		if _, err := decodeInventoryOnce("tenant/app", bad); err == nil {
			t.Fatal("non-canonical inventory accepted")
		}
	}
}

func BenchmarkInventoryDecode(b *testing.B) {
	inv, _ := deployment.NewInventory([32]byte{7}, "tenant", "app", "deploy")
	raw, _ := inv.Encode()
	b.Run("decode", func(b *testing.B) {
		for range b.N {
			_, _ = deployment.DecodeInventory(raw)
		}
	})
	b.Run("memo", func(b *testing.B) {
		for range b.N {
			_, _ = decodeInventoryOnce("tenant/app", raw)
		}
	})
}
