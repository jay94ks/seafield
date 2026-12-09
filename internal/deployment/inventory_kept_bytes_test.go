// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"testing"
)

// A decoded Inventory encodes to the bytes it came from without marshalling
// again; a copy keeps them; a change (clone) drops them and encodes afresh.
func TestInventoryKeepsItsDecodedBytes(t *testing.T) {
	built, err := NewInventory([32]byte{7}, "tenant", "app", "main")
	if err != nil {
		t.Fatal(err)
	}
	if built.raw != nil {
		t.Fatal("a built Inventory has no decoded bytes")
	}
	raw, err := built.Encode()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeInventory(raw)
	if err != nil || !bytes.Equal(decoded.raw, raw) {
		t.Fatal("decode did not keep its bytes", err)
	}
	again, err := decoded.Encode()
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatal("kept bytes", err)
	}
	again[0] = 'X' // the caller owns what it received
	if third, _ := decoded.Encode(); !bytes.Equal(third, raw) {
		t.Fatal("a caller changed the kept bytes")
	}
	copied, err := decoded.Copy()
	if err != nil || !bytes.Equal(copied.raw, raw) {
		t.Fatal("copy dropped the kept bytes", err)
	}
	changed, err := decoded.clone()
	if err != nil || changed.raw != nil {
		t.Fatal("a change kept the old bytes", err)
	}
	fresh, err := changed.Encode()
	if err != nil || bytes.Equal(fresh, raw) || changed.Revision() != decoded.Revision()+1 {
		t.Fatal("a changed Inventory encoded its old bytes", err)
	}
	if again, err := DecodeInventory(fresh); err != nil || again.Revision() != changed.Revision() {
		t.Fatal("fresh encoding", err)
	}
}

// Under the shadow check an in-place change of a decoded Inventory, which
// every change path must avoid, is caught at Encode.
func TestInventoryKeptBytesShadowCatchesInPlaceChange(t *testing.T) {
	if !checkKeptBytes() {
		t.Skip("SFC_VALIDATE=shadow only")
	}
	built, _ := NewInventory([32]byte{7}, "tenant", "app", "main")
	raw, _ := built.Encode()
	decoded, err := DecodeInventory(raw)
	if err != nil {
		t.Fatal(err)
	}
	decoded.d.Stopping = true
	defer func() {
		if recover() == nil {
			t.Fatal("in-place change not caught")
		}
	}()
	_, _ = decoded.Encode()
}
