// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

func TestOnlyIngressDiffersNamesAnyOtherChangedStep(t *testing.T) {
	f := makeFixture(t)
	build := func(host, image string) Blueprint {
		c := smallCompose(t)
		i := &IngressDeclaration{Node: "node-b", Host: host, Listeners: []ListenerDeclaration{{Address: "192.0.2.12:8080"}}, Runtime: DefaultIngressRuntime}
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/readyz"
		c.Sfc.Ingress = i
		if image != "" {
			web := c.Services["web"]
			web.Image = image
			c.Services["web"] = web
		}
		b, err := Compile(c, f.c, contextFor(t, f))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	base := build("app.test", "")
	if key, ok := OnlyIngressDiffers(base, build("other.test", "")); !ok {
		t.Fatal("ingress-only change", key)
	}
	changed := build("app.test", "docker.io/library/nginx@sha256:"+strings.Repeat("b", 64))
	if key, ok := OnlyIngressDiffers(base, changed); ok || !strings.Contains(key, "web") {
		t.Fatal("task change not named", key)
	}
}
