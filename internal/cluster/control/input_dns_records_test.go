// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/dnsrecords"
)

func TestInputChangeTakesDNSRecordsChanges(t *testing.T) {
	doc := func(action string, v DNSRecordsChange) []byte {
		raw, _ := json.Marshal(v)
		b, _ := json.Marshal(map[string]any{"schema": 1, "action": action, "expected": 2, "payload": json.RawMessage(raw)})
		return b
	}
	text := func(n int) *string { s := strings.Repeat("a", n); return &s }
	slot := dnsrecords.Slot{ID: "s1", SourceText: text(dnsrecords.MaxText)}
	record := dnsrecords.Record{ID: "r1", Name: "@", Kind: "txt", TTL: 300, Slots: []dnsrecords.Slot{slot}}
	changes := map[string]DNSRecordsChange{
		DNSRecordAddAction:    {Domain: "example.com", Record: &record},
		DNSRecordSetAction:    {Domain: "example.com", Record: &record},
		DNSRecordRemoveAction: {Domain: "example.com", RecordID: "r1"},
		DNSSlotAddAction:      {Domain: "example.com", RecordID: "r1", Slot: &slot},
		DNSSlotSetAction:      {Domain: "example.com", RecordID: "r1", Slot: &slot},
		DNSSlotRemoveAction:   {Domain: "example.com", RecordID: "r1", SlotID: "s1"},
		DNSRecordsClearAction: {Domain: "example.com"},
	}
	for action, change := range changes {
		c, err := InputChange(doc(action, change), "alice")
		if err != nil || c.Action != action || c.Expected != 2 {
			t.Fatal(action, c, err)
		}
		var back DNSRecordsChange
		if json.Unmarshal(c.Payload, &back) != nil || back.Domain != "example.com" {
			t.Fatal(action, string(c.Payload))
		}
	}
	// Twenty long txt slots (40KiB) fit in one record-add; more than
	// 64KiB together does not.
	many := record
	many.Slots = nil
	for i := 0; i < 20; i++ {
		many.Slots = append(many.Slots, dnsrecords.Slot{ID: "s" + strings.Repeat("x", i+1), SourceText: text(dnsrecords.MaxText)})
	}
	if _, err := InputChange(doc(DNSRecordAddAction, DNSRecordsChange{Domain: "example.com", Record: &many}), "alice"); err != nil {
		t.Fatal(err)
	}
	for i := 20; i < dnsrecords.MaxSlots; i++ {
		many.Slots = append(many.Slots, dnsrecords.Slot{ID: "s" + strings.Repeat("x", i+1), SourceText: text(dnsrecords.MaxText)})
	}
	if _, err := InputChange(doc(DNSRecordAddAction, DNSRecordsChange{Domain: "example.com", Record: &many}), "alice"); err == nil {
		t.Fatal("over 64KiB accepted")
	}
}
