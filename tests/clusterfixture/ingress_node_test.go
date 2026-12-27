// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A child node with its ingress module on comes up and stays in the cluster
// across a restart: the gateway fixture's base (stage 1b).
func TestIngressGatewayNodeStartsAndRestarts(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(2), Ingress(ServerID(1), ""))
	if err := c.Restart(1); err != nil {
		t.Fatal("gateway node did not come back", err)
	}
	log := c.Log(1).Text()
	if strings.Contains(log, "panic") {
		t.Fatal("gateway node log has a panic")
	}
	// The shutdown stage of the first run only exists when the ingress
	// manager was open: the module really was on.
	if !strings.Contains(log, "runtime shutdown: stage=ingress ") {
		t.Fatal("the node did not run its ingress module", log)
	}
}
