// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestAppDefaultServerIsExportedByName(t *testing.T) {
	names := map[string]string{"0123456789abcdef": "node-a"}
	facts, notes := appFacts([]control.AppDeclaration{
		{Tenant: "t", App: "here", DefaultNode: "0123456789abcdef"},
		{Tenant: "t", App: "left", DefaultNode: "fedcba9876543210"},
		{Tenant: "t", App: "none"},
	}, names)
	if len(facts) != 3 || facts[0].DefaultNode != "node-a" || facts[1].DefaultNode != "" || facts[2].DefaultNode != "" {
		t.Fatalf("facts = %+v", facts)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "t/left") {
		t.Fatalf("notes = %v", notes)
	}
}
