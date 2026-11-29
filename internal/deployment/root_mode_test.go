// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload"
)

// Root mode (devel/design/root-containers.md): user root or "0:0" keeps
// the engine's default capabilities less NET_RAW and MKNOD, drops
// no-new-privileges and leaves the root filesystem writable, for app
// services too. Any other UID 0 is still refused.
func TestComposeRootModeShape(t *testing.T) {
	image := "docker.io/library/golang@sha256:" + strings.Repeat("a", 64)
	for _, user := range []string{"root", `"0:0"`} {
		c, err := ParseCompose([]byte("name: build\nservices:\n  web:\n    image: " + image + "\n    user: " + user + "\n"))
		if err != nil {
			t.Fatal(user, err)
		}
		s := c.Services["web"]
		if !s.RootMode() || s.User != workload.RootUser || !slices.Equal(s.CapDrop, workload.RootCapDrop) || len(s.SecurityOpt) != 0 || s.ReadOnly == nil || *s.ReadOnly {
			t.Fatalf("%s: %+v", user, s)
		}
		if names := c.RootServices(); len(names) != 1 || names[0] != "web" {
			t.Fatal("root services", names)
		}
	}
	if c, err := ParseCompose([]byte("name: build\nservices:\n  web:\n    image: " + image + "\n    user: root\n    read_only: true\n")); err != nil || !*c.Services["web"].ReadOnly {
		t.Fatal("read-only root service", err)
	}
	for _, user := range []string{`"0:1000"`, `"1000:0"`, `"0"`} {
		if _, err := ParseCompose([]byte("name: build\nservices:\n  web:\n    image: " + image + "\n    user: " + user + "\n")); err == nil {
			t.Fatal("UID 0 outside root mode accepted", user)
		}
	}
	for _, extra := range []string{"cap_drop: [ALL]", "security_opt: [\"no-new-privileges:true\"]", "cap_drop: [NET_RAW]"} {
		if _, err := ParseCompose([]byte("name: build\nservices:\n  web:\n    image: " + image + "\n    user: root\n    " + extra + "\n")); err == nil {
			t.Fatal("root mode with other privileges accepted", extra)
		}
	}
	c, err := ParseCompose([]byte("name: build\nservices:\n  web:\n    image: " + image + "\n"))
	if err != nil || c.Services["web"].RootMode() || !slices.Equal(c.Services["web"].CapDrop, []string{"ALL"}) || !*c.Services["web"].ReadOnly {
		t.Fatal("non-root service changed", err)
	}
}

// A root-mode service plans only on a node where the tenant holds a grant.
func TestCompileRootModeNeedsGrant(t *testing.T) {
	f := makeFixture(t)
	input := smallCompose(t)
	web := input.Services["web"]
	no := false
	web.User, web.CapDrop, web.SecurityOpt, web.ReadOnly = workload.RootUser, slices.Clone(workload.RootCapDrop), nil, &no
	input.Services["web"] = web
	ctx := contextFor(t, f)
	if _, err := Compile(input, f.c, ctx); err == nil || !strings.Contains(err.Error(), "ROOT_GRANT_REQUIRED") {
		t.Fatal("root service planned without a grant", err)
	}
	node := ctx.Nodes["node-a"]
	node.RootGranted = true
	ctx.Nodes["node-a"] = node
	if _, err := Compile(input, f.c, ctx); err != nil {
		t.Fatal("granted root service", err)
	}
}
