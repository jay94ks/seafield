// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestVolumeMounts(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	code, out := f.do("GET", "/api/v1/t/shop/volumes/mysql-data/mounts", nil)
	if code != 200 || len(out["nodes"].([]any)) != 0 {
		t.Fatal(code, out)
	}
	fake.SetVolumeMounts("shop", "mysql-data", []sfc.VolumeMount{{Node: "n2", Consumers: 2, Writable: true, State: "detached", Error: "no route"}})
	code, out = f.do("GET", "/api/v1/t/shop/volumes/mysql-data/mounts", nil)
	if code != 200 || !hasItem(map[string]any{"items": out["nodes"]}, "node", "n2") {
		t.Fatal(code, out)
	}
	if code, out = f.do("GET", "/api/v1/t/shop/volumes/nope/mounts", nil); code != 404 {
		t.Fatal(code, out)
	}
}
