// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// An apps book that no longer passes its own checkpoint checks refuses
// every app change as Invalid; the explanation names the app and the check.
func TestAppsCheckpointNamesTheFailingApp(t *testing.T) {
	p, s, a, _ := appHistoryFixture(t)
	if _, _, why := p.appsCheckpointBody(s, a, 0); why != "" {
		t.Fatalf("fixture book refused: %s", why)
	}
	source := a.entries[appKey("tenant", "app")]
	body := []byte("name: app\n")
	source.LastVersion = 7
	source.Versions = []appVersion{{AppRevisionView: AppRevisionView{Revision: 7, Tenant: "tenant", App: "app", Deployment: "deploy", Digest: sha256.Sum256(body), Plan: [32]byte{1}, Length: len(body), SubmittedBy: "admin", Operation: "original", AcceptedAt: 20, CompletedAt: 9, Source: "upload", Status: "Retired", OriginalRetained: true}, Body: body}}
	a.entries[appKey("tenant", "app")] = source
	_, _, why := p.appsCheckpointBody(s, a, 0)
	if !strings.HasPrefix(why, "VERSIONS_COMPLETED_BEFORE_ACCEPTED(revision=7 accepted=20 completed=9)") || !strings.HasSuffix(why, "app=tenant/app") {
		t.Fatalf("why = %q", why)
	}
	if validAppVersions(source) {
		t.Fatal("validAppVersions accepts what appVersionsRefusal refuses")
	}
	source.Versions[0].CompletedAt = 30
	if why := appVersionsRefusal(source); why != "" || !validAppVersions(source) {
		t.Fatalf("valid history refused: %q", why)
	}
	source.LastVersion = 8
	if why := appVersionsRefusal(source); why != "LAST_VERSION(last=8 newest=7)" {
		t.Fatalf("why = %q", why)
	}
}

// A stored app row that no longer decodes is named by the first check that
// refuses it, so a book that every app change trips over can be found.
func TestStoredAppRefusalNamesTheInventoryCheck(t *testing.T) {
	_, _, a, _ := appHistoryFixture(t)
	raw, err := a.entries[appKey("tenant", "app")].Inventory.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if why := deployment.StoredAppRefusal(nil, raw); why != "" {
		t.Fatalf("valid inventory refused: %s", why)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["Schema"] = 2
	broken, _ := json.Marshal(fields)
	if why := deployment.StoredAppRefusal(nil, broken); why != "INVENTORY_HEADER" {
		t.Fatalf("why = %q", why)
	}
}

// An advance refused because the next execution fails its stored checks
// names that check too.
func TestAdvanceRefusalNamesTheExecutionCheck(t *testing.T) {
	err := &deployment.InputError{Code: "ADVANCE_INVALID_EXECUTION"}
	if got := advanceRefusal(err, deployment.Execution{}); got != "ADVANCE_INVALID_EXECUTION HEADER" {
		t.Fatalf("got %q", got)
	}
	if got := advanceRefusal(&deployment.InputError{Code: "REVISION"}, deployment.Execution{}); got != "ADVANCE_REVISION" {
		t.Fatalf("got %q", got)
	}
}
