// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A container read that gets no usable answer from the container's server
// says so with a valid refusal naming that server, never a bare
// "unavailable" (lab jay2 w2, 2026-12-01).
func TestContainerReadNamesTheUnreachableServer(t *testing.T) {
	q := api.ContainerObserveQuery{Tenant: "vt", Query: containerops.Query{Selection: containerops.Selection{App: "x8app"}}}
	r := ownerUnreachable(containerops.Target{Node: "jay2"}, q, "the server that runs this container could not be asked: "+readFailureKind(fmt.Errorf("dial 198.19.100.2:7443: %w", context.DeadlineExceeded)))
	if !r.Valid() || r.Code != api.RefuseOwnerUnreachable || !strings.HasPrefix(r.Reason, "server jay2: ") || !strings.HasSuffix(r.Reason, "timed out") || strings.Contains(r.Reason, "198.19") || len(r.Reason) > api.MaxRefusalReason {
		t.Fatal("refusal is not a valid bounded owner refusal", r)
	}
	if r.Target == nil || r.Target.Tenant != "vt" || r.Target.Kind != "app" || r.Target.Name != "x8app" {
		t.Fatal("refusal does not name the app", r.Target)
	}
	if !strings.Contains(r.Text(), "OWNER_UNREACHABLE") {
		t.Fatal("text lost the code", r.Text())
	}
}
