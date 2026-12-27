// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

func TestTaskFromKey(t *testing.T) {
	for key, want := range map[string]TaskInstance{
		"workload/task/shop/web/server":           {Service: "server"},
		"workload/task/shop/web/server/node-a/r2": {Service: "server", Node: "node-a", Ordinal: 2},
	} {
		tenant, app, got, err := TaskFromKey(key)
		if err != nil || tenant != "shop" || app != "web" || got != want {
			t.Fatal(key, tenant, app, got, err)
		}
	}
	for _, key := range []string{"", "workload/task/shop/web", "workload/task/shop/web/server/node-a", "workload/task/shop/web/server/node-a/r0", "workload/volume/shop/web/data"} {
		if _, _, _, err := TaskFromKey(key); err == nil {
			t.Fatal(key, "accepted")
		}
	}
}
