// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestEngineOpsTableBuilds(t *testing.T) {
	if _, err := (&Runtime{}).newEngineOps(); err != nil {
		t.Fatal(err)
	}
}

func TestEngineEventHandlersBuild(t *testing.T) {
	if _, err := engine.NewEventsConsumer((&Runtime{}).engineEventHandlers(), engine.EventsCursor{}, func(engine.EventsCursor) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeEngineOpsRegisteredAndNotReadyBeforeStart(t *testing.T) {
	table, err := (&Runtime{}).newEngineOps()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	table.Each(func(p engine.OpsPurpose, op string) {
		if p == engine.OpsVolume {
			got[op] = true
		}
	})
	for _, op := range []string{"mount", "unmount", "create", "get", "list", "remove"} {
		if !got[op] {
			t.Fatal("volume op not registered", op)
		}
	}
	body, _ := json.Marshal(volumes.VolumeGetQ{Request: engine.Request{Schema: 1, Op: "get", OpID: opID(), BootID: bootID()}, Name: "sfc-fixed-x"})
	a := table.Serve(context.Background(), engine.OpsVolume, body)
	var reply volumes.VolumeGetA
	if err := json.Unmarshal(a.Body, &reply); err != nil || reply.Result != engine.OpsNotApplied || reply.Reason != engine.OpsNotReady {
		t.Fatal(string(a.Body), err)
	}
}

// The envelope ID types change to string with the engine contract update;
// only these two helpers follow it.
func opID() string   { return "op1" }
func bootID() string { return "boot2" }
