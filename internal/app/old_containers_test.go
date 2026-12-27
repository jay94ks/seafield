// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/moby/moby/client"
)

// Only the running containers of this app that the old cluster made are
// stopped, each after it is on disk.
func TestStopOldContainers(t *testing.T) {
	old := strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)
	row := func(id, owner, kind, key string) map[string]any {
		return map[string]any{"Id": strings.Repeat(id, 64), "Labels": map[string]string{"org.sfc.owner": owner, "org.sfc.kind": kind, "org.sfc.key": key}}
	}
	listed := []map[string]any{
		row("1", old, "container", "workload/task/shop/web/front"),
		row("2", old, "container", "workload/task/shop/web/back"),
		row("3", old, "container", "workload/task/shop/other/front"), // another app
		row("4", old, "container", "workload/task/else/web/front"),   // another tenant
		row("5", "new/owner", "container", "workload/task/shop/web/front"),
		row("6", "", "container", ""),
	}
	dir := t.TempDir()
	var mu sync.Mutex
	var stopped []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.HasSuffix(q.URL.Path, "/containers/json") {
			_ = json.NewEncoder(w).Encode(listed)
			return
		}
		parts := strings.Split(q.URL.Path, "/")
		if len(parts) >= 3 && parts[len(parts)-1] == "stop" {
			id := parts[len(parts)-2]
			record, err := engine.ReadCutoverStops(dir)
			if err != nil || !slices.ContainsFunc(record, func(s engine.CutoverStop) bool { return s.ID == id }) {
				t.Error("stopped before it was recorded", id, err)
			}
			mu.Lock()
			stopped = append(stopped, id[:1])
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	api, err := client.New(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{docker: &engine.Client{API: api}, owner: "new/owner", engineStopListDir: dir}
	goal, _ := json.Marshal(deployment.OldContainerStop{Owners: []string{old}})
	step := deployment.Step{Kind: "stop-old", Goal: goal}
	for range 2 {
		if err = r.stopOldContainers(context.Background(), "shop", "web", step); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(stopped)
	if !slices.Equal(stopped, []string{"1", "1", "2", "2"}) {
		t.Fatal("stopped", stopped)
	}
	record, err := engine.ReadCutoverStops(dir)
	if err != nil || len(record) != 2 || record[0].Key != "workload/task/shop/web/front" || record[0].At == 0 {
		t.Fatal("record", record, err)
	}
}
