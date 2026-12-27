// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
)

// Every server an item names that the bundle's nodes do not carry is named at
// once, by kind, item and server, whether the item names it by the old id or by
// name; a tenant that still lists a node removed long ago is among them.
func TestCheckNodeReferencesNamesEveryMissingServer(t *testing.T) {
	item := func(kind, id, data string) exportbundle.Item {
		return exportbundle.Item{Kind: kind, OldID: id, Data: []byte(data)}
	}
	nodes := []exportbundle.Item{
		item("nodes", "jay1", `{"Name":"jay1","OldNodeID":"00000000000000a1","OldOwners":["`+strings.Repeat("a", 64)+"/"+strings.Repeat("b", 64)+`"]}`),
	}
	whole := append([]exportbundle.Item{}, nodes...)
	whole = append(whole,
		item("tenants", "hsim", `{"ID":"hsim","AllowedNodes":["00000000000000a1"]}`),
		item("networks", "hsim/lan", `{"Tenant":"hsim","Name":"lan","Members":[{"Node":"00000000000000a1"}]}`),
		item("quotas", "/jay1", `{"Node":"jay1"}`),
		item("storage", "jay1/data", `{"Node":"jay1","ID":"data"}`),
	)
	if err := checkNodeReferences(exportbundle.Bundle{Items: whole}); err != nil {
		t.Fatalf("a bundle whose references all resolve: %v", err)
	}

	broken := append([]exportbundle.Item{}, whole...)
	broken = append(broken,
		item("tenants", "mnn", `{"ID":"mnn","AllowedNodes":["00000000000000a1","00000000000000f9"]}`),
		item("networks", "mnn/lan", `{"Tenant":"mnn","Name":"lan","Members":[{"Node":"00000000000000e5"}]}`),
		item("registries", "hosted/mnn/main", `{"Type":"hosted","Spec":{"Tenant":"mnn","ID":"main","Node":"00000000000000d4"}}`),
		item("quotas", "mnn/jay9", `{"Tenant":"mnn","Node":"jay9"}`),
		item("volumes", "mnn/app/data", `{"Node":"jay8"}`),
	)
	err := checkNodeReferences(exportbundle.Bundle{Items: broken})
	if !errors.Is(err, exportbundle.ErrImport) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"tenants/mnn names the old node 00000000000000f9",
		"networks/mnn/lan names the old node 00000000000000e5",
		"registries/hosted/mnn/main names the old node 00000000000000d4",
		"quotas/mnn/jay9 names the node jay9",
		"volumes/mnn/app/data names the node jay8",
		"5 reference(s)",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "hsim") {
		t.Fatalf("a reference that resolves is named: %v", err)
	}
}
