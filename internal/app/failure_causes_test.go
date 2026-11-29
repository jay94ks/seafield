// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestFailureCausesNameTheAppAndCode(t *testing.T) {
	image := &appFailure{tenant: "vt", app: "vt-bk-pull", kind: "task", task: "web-1", err: fmt.Errorf("resolve: %w", &registryclient.Error{Code: "INVALID_IMAGE"})}
	other := &appFailure{tenant: "vt", app: "plain", kind: "task", task: "db-1", err: errors.New("boom")}
	err := errors.Join(
		passStep("node-lifecycle", &sfcp.PeerUnreachableError{Peer: "jay3", Err: errors.New("dial")}),
		passStep("managed", fmt.Errorf("app workload reconciliation: %w", errors.Join(image, other))),
		passStep("certificates", errors.New("no")),
	)
	got := failureCauses(err)
	want := []observability.Cause{
		{Step: "node-lifecycle", Code: "PEER_UNREACHABLE", Node: "jay3"},
		{Step: "managed", Code: "INVALID_IMAGE", Tenant: "vt", App: "vt-bk-pull", Task: "web-1"},
		{Step: "managed", Tenant: "vt", App: "plain", Task: "db-1"},
		{Step: "certificates"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("causes = %+v", got)
	}
	if image.Error() != "app vt/vt-bk-pull task web-1: resolve: INVALID_IMAGE" {
		t.Fatalf("log text changed: %q", image.Error())
	}
	var reg *registryclient.Error
	if !errors.As(err, &reg) {
		t.Fatal("cause no longer reachable")
	}
}

func TestFailureCausesAreBounded(t *testing.T) {
	var errs []error
	for i := range observability.MaxCauses + 5 {
		errs = append(errs, &appFailure{tenant: "t", app: fmt.Sprint("a", i), task: "x", err: errors.New("e")})
	}
	if got := failureCauses(passStep("managed", errors.Join(errs...))); len(got) != observability.MaxCauses {
		t.Fatalf("len = %d", len(got))
	}
}

func TestFailureCausesNeverBreakTheReport(t *testing.T) {
	long := "workload/task/vt/vt-bk-pull/" + strings.Repeat("x", 300)
	err := passStep("managed", errors.Join(
		&appFailure{tenant: "vt", app: "vt-bk-pull", kind: "task", task: long, err: &registryclient.Error{Code: "not a code"}},
		&appFailure{tenant: "vt", app: "web", kind: "task", task: "workload/task/vt/web/web-1", err: errors.New("x")},
		&appFailure{tenant: strings.Repeat("t", 200), app: "a", task: "x", err: errors.New("x")},
	))
	got := failureCauses(err)
	if len(got) != 2 {
		t.Fatalf("causes = %+v", got)
	}
	for _, c := range got {
		if !c.Valid() || len(c.Task) > maxTask || c.Code != "" {
			t.Fatalf("cause = %+v", c)
		}
	}
	if got[1].Task != "web-1" {
		t.Fatalf("short task = %q", got[1].Task)
	}
}
