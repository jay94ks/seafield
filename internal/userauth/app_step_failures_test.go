// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

// A tenant reads only its own app's failing steps, without error text.
func TestAppStepFailureLines(t *testing.T) {
	report := observability.Report{Node: "node-a", At: 1000, Host: &observability.Host{Unready: &observability.Unready{Causes: []observability.Cause{
		{Step: "managed", Tenant: "shop", App: "web", Task: "web/1"},
		{Step: "managed", Tenant: "shop", App: "db", Code: "INVALID_IMAGE"},
		{Step: "managed", Tenant: "other", App: "web"},
		{Step: "node-disks"},
	}}}}
	got := appStepFailureLines([]observability.Report{report}, 1000, "shop", "web")
	if want := []string{"server node-a fails on step web/1: no code; the server's log has why"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
