// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func useValidateMode(t *testing.T, m validateModeValue) {
	t.Helper()
	forgetValidatePasses()
	validateModeOverride.Store(&m)
	t.Cleanup(func() {
		validateModeOverride.Store(nil)
		forgetValidatePasses()
	})
}

// A stage whose inputs are unchanged since it passed is not run again; a
// change under its inputs runs it, and a refusal still refuses.
func TestValidateSkipsOnlyUnchangedStages(t *testing.T) {
	f := newNodeStorageFixture(t)
	useValidateMode(t, validateIncremental)
	if err := f.p.Validate(f.s, f.s, state.Command{}); err != nil {
		t.Fatal(err)
	}
	skipped := validateSkipped.Load()
	if err := f.p.Validate(f.s, f.s, state.Command{}); err != nil {
		t.Fatal(err)
	}
	if validateSkipped.Load() == skipped {
		t.Fatal("an unchanged state ran every stage again")
	}
	// Break one book that only a skippable stage reads.
	cmd := state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: "break", Key: TunnelReconnectKey, Value: "x"}
	_, r, err := state.ApplyReduced(f.s, f.s.Index()+1, cmd, f.p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) {
		return map[string][]byte{TunnelReconnectKey: []byte("not a book")}, state.Applied
	})
	if err != nil || r.Code != state.Invalid {
		t.Fatalf("broken tunnel book: %v %v", r, err)
	}
}

// Under shadow, a full and an incremental run are compared on every call.
func TestValidateShadowComparesBothWays(t *testing.T) {
	f := newNodeStorageFixture(t)
	useValidateMode(t, validateShadow)
	compared := shadowCompared.Load()
	for range 2 {
		if err := f.p.Validate(f.s, f.s, state.Command{}); err != nil {
			t.Fatal(err)
		}
	}
	if shadowCompared.Load() != compared+2 {
		t.Fatal("shadow did not compare")
	}
}

// A read outside a stage's declared inputs is named.
func TestValidateUndeclaredRead(t *testing.T) {
	f := newNodeStorageFixture(t)
	log := &state.ReadLog{}
	s := f.s.Recording(log)
	s.Object("control/members")
	s.Objects("workload/volume/")
	s.Index()
	c := validateCheck{name: "x", inputs: []string{"control/members"}}
	if why := c.undeclared(log); !strings.Contains(why, "workload/volume/") {
		t.Fatal(why)
	}
	c.inputs = append(c.inputs, "workload/volume")
	if why := c.undeclared(log); why != state.ReadIndex {
		t.Fatal(why)
	}
	c.other = []string{state.ReadIndex}
	if why := c.undeclared(log); why != "" {
		t.Fatal(why)
	}
}

// Each stage name of the old fixed sequence is still reported, in order.
func TestValidateStageNamesKeepOrder(t *testing.T) {
	want := []string{"node-shells", "certificates", "ingress", "image-builds", "registry-maintenance", "image-cache", "tunnels", "compactions", "catalog", "tenant-retirements", "members", "resources", "volumes", "registries", "external-registries", "registry-refs", "node-storage", "fixed-volumes", "vault", "apps", "resource-projection", "app-commands", "task-dns", "checkers", "app-bindings", "move-uploads", "storage"}
	var got []string
	for _, c := range validateChecks {
		if len(got) == 0 || got[len(got)-1] != c.name {
			got = append(got, c.name)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatal(got)
	}
}
