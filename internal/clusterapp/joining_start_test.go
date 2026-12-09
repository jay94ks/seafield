// SPDX-License-Identifier: Apache-2.0

package clusterapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// startingDriver starts the container inside the journal step, as Recover
// does: the step holds the entry while the Engine's start runs.
type startingDriver struct {
	o    *Owner
	spec ContainerSpec
}

func (d startingDriver) Execute(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	_, id, err := d.o.driver.parameters(key, op.Target)
	if err != nil {
		return reconcile.EffectUnknown, err
	}
	if err = d.o.driver.start(ctx, key, d.spec, id, "c1"); err != nil {
		return reconcile.EffectUnknown, err
	}
	return reconcile.EffectApplied, nil
}
func (d startingDriver) Recover(ctx context.Context, key string, op reconcile.Operation) (reconcile.Outcome, error) {
	return d.Execute(ctx, key, op)
}

// The Engine asks Joining while it starts the container, before the start
// returns. Joining admits the container being started at once, without
// waiting for the journal step that holds the entry (lab 2026-12-03: the
// start waited out its 30s client timeout on every rolling replacement).
func TestJoiningAdmitsTheContainerBeingStarted(t *testing.T) {
	j, err := reconcile.OpenJournal(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	spec := ContainerSpec{Schema: 1, App: Web, Image: "sha256:aa", Digest: "sha256:bb", Bridge: "bridge/sys", BridgeGeneration: 1, Address: netip.MustParseAddr("10.254.7.2"), User: "10001", Cmd: []string{"/web"}}
	raw, _ := json.Marshal(spec)
	key := journalKey(Web)
	res := reconcile.Resource{Present: true, Generation: 1, Spec: string(raw)}
	o := &Owner{journal: j, driver: &driver{engine: &engine.Client{Owner: "node-a"}}}
	_, id, err := o.driver.parameters(key, res)
	if err != nil {
		t.Fatal(err)
	}
	at := []netip.Prefix{netip.MustParsePrefix("10.254.7.2/24")}
	type answer struct{ handled, allow bool }
	asked := make(chan answer, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/containers/c1/start") {
			// The Engine's sbJoin asks sfcd before the start answers.
			done := make(chan answer, 1)
			go func() { h, a := o.Joining(id.Name, id.Labels, at); done <- answer{h, a} }()
			select {
			case a := <-done:
				asked <- a
			case <-time.After(3 * time.Second):
				asked <- answer{}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	api, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	o.driver.engine.API = api
	if err = j.Desired(key, reconcile.Desired{Revision: 1, Resource: res}, 1); err != nil {
		t.Fatal(err)
	}
	if err = j.Step(context.Background(), key, startingDriver{o: o, spec: spec}); err != nil {
		t.Fatal(err)
	}
	if a := <-asked; !a.handled || !a.allow {
		t.Fatal("the container being started was not admitted at once", a)
	}
	// Once the start returned, only the journal answers: another address
	// is refused.
	if handled, allow := o.Joining(id.Name, id.Labels, []netip.Prefix{netip.MustParsePrefix("10.254.7.9/24")}); !handled || allow {
		t.Fatal("other address admitted")
	}
	o.driver.mu.Lock()
	defer o.driver.mu.Unlock()
	if len(o.driver.starting) != 0 {
		t.Fatal("start left its entry", o.driver.starting)
	}
}
