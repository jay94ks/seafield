// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

// A replica's key names the service it is a copy of, so its container events
// and its hand-over are recorded like a single Task's.
func TestManagedTaskService(t *testing.T) {
	for key, want := range map[string]string{
		"workload/task/shop/web/server":           "server",
		"workload/task/shop/web/server/node-a/r2": "server",
		"workload/task/shop/web/server/node-a":    "",
		"workload/task/shop/other/server":         "",
	} {
		got, err := managedTaskService(key, "shop", "web")
		if got != want || (err == nil) != (want != "") {
			t.Fatal(key, got, err)
		}
	}
}
