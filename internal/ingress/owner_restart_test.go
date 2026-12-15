// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// A gateway backend whose owner was lost (empty view) and came back under the
// same Raft task generation serves again instead of failing every pass.
func TestGatewayBackendOwnerRestartSameGeneration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := &grantDeps{boundaryDependencies: boundaryDependencies{}, target: "127.0.0.1:1"}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	key := "ingress/app/team/app/http/gw"
	mk := func(binding uint64, bs ...BackendSpec) Spec {
		s := sharedTestSpec("team", key, "g.test", "http://127.0.0.1:1")
		s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
		s.Services[0].Backends = bs
		s.ViaGrant, s.DynamicBackends, s.BindingRevision = true, true, binding
		return s
	}
	base := sharedTestSpec("team", key, "g.test", "http://127.0.0.1:1").Services[0].Backends[0]
	g := func(task string, gen uint64) BackendSpec {
		b := grantBackend(base, strings.Repeat("ab", 32))
		b.ID, b.Task, b.Port, b.Generation, b.Revision = "coord", task, 8470, gen, gen
		return b
	}
	steps := []struct {
		name string
		spec Spec
	}{
		{"initial", mk(100, g("task/coord", 3))},
		{"owner lost: suspended", func() Spec { b := g("task/coord", 3); b.Suspended = true; return mk(101, b) }()},
		{"owner back same gen", mk(102, g("task/coord", 3))},
		{"owner lost: empty", mk(103)},
		{"owner back same gen after empty", mk(104, g("task/coord", 3))},
		{"new generation (task restarted)", mk(105, g("task/coord", 4))},
		{"surge: gen3 draining + gen4", func() Spec { old := g("task/coord", 3); old.Draining = true; return mk(106, old, g("task/coord", 4)) }()},
		{"gen4 only", mk(107, g("task/coord", 4))},
	}
	for i, st := range steps {
		s := st.spec
		var err error
		if i == 0 {
			err = m.Reconcile(ctx, key, 5, 2, &s)
			time.Sleep(300 * time.Millisecond)
		} else {
			err = m.Reconcile(ctx, key, 5, 2, &s)
		}
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
	}
}
