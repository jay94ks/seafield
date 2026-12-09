// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestInputChangeTakesIngressTreeChanges(t *testing.T) {
	doc := func(action string, v IngressTreeChange) []byte {
		raw, _ := json.Marshal(v)
		b, _ := json.Marshal(map[string]any{"schema": 1, "action": action, "expected": 3, "payload": json.RawMessage(raw)})
		return b
	}
	slot, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "t", Name: "shop", Service: "web", Port: 80}}}})
	change := IngressTreeChange{Scope: "t", Ops: []tree.Op{{Op: tree.OpSlotAdd, Address: "shop.example.com/", Value: slot}}}
	for _, action := range []string{IngressTreeChangeAction, IngressSlotControlAction, IngressACMEAction} {
		c, err := InputChange(doc(action, change), "alice")
		if err != nil || c.Action != action || c.Expected != 3 {
			t.Fatal(action, c, err)
		}
		var back IngressTreeChange
		if canonical(c.Payload, &back) != nil || len(back.Ops) != 1 || !bytes.Equal(back.Ops[0].Value, slot) {
			t.Fatal(string(c.Payload))
		}
	}
	// A static body of 40KiB fits; a document over 64KiB does not.
	body, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: bytes.Repeat([]byte("a"), 40<<10)}})
	if _, err := InputChange(doc(IngressTreeChangeAction, IngressTreeChange{Scope: "t", Ops: []tree.Op{{Op: tree.OpSlotAdd, Address: "a.example.com/x", Value: body}}}), "alice"); err != nil {
		t.Fatal(err)
	}
	big, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: bytes.Repeat([]byte("a"), 60<<10)}})
	if _, err := InputChange(doc(IngressTreeChangeAction, IngressTreeChange{Scope: "t", Ops: []tree.Op{{Op: tree.OpSlotAdd, Address: "a.example.com/x", Value: big}}}), "alice"); err == nil {
		t.Fatal("over 64KiB accepted")
	}
}
