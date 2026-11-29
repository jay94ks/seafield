// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
)

// A root-mode Task is refused before Create and Start unless this
// server's node.yaml lets its tenant, whatever the spec says.
func TestRootGateFollowsNodeYAML(t *testing.T) {
	root := ContainerSpec{Process: &Process{Root: true, User: RootUser}}
	plain := ContainerSpec{Process: &Process{User: "10001:10001"}}
	key := "workload/task/build/ci/runner"
	if TaskTenant(key) != "build" || TaskTenant("workload/volume/build/x/y") != "" || TaskTenant("workload/task/build") != "" {
		t.Fatal("TaskTenant")
	}
	d := &DockerDriver{}
	if err := d.rootGate(key, root); !errors.Is(err, ErrRootNotAllowed) {
		t.Fatal("no node.yaml policy let a root Task through", err)
	}
	if err := d.rootGate(key, plain); err != nil {
		t.Fatal("non-root Task refused", err)
	}
	d.RootAllowed = func(tenant string) bool { return tenant == "build" }
	if err := d.rootGate(key, root); err != nil {
		t.Fatal("allowed tenant refused", err)
	}
	if err := d.rootGate("workload/task/shop/web/web", root); !errors.Is(err, ErrRootNotAllowed) {
		t.Fatal("other tenant let through", err)
	}
}

// Root mode creates with RootCapDrop and no no-new-privileges, and a
// container made either way does not match the other mode's spec.
func TestRootModePrivileges(t *testing.T) {
	root := ContainerSpec{Process: &Process{Root: true}}
	plain := ContainerSpec{Process: &Process{}}
	if !slices.Equal(root.capDrop(), RootCapDrop) || root.securityOpt() != nil || !slices.Equal(plain.capDrop(), []string{"ALL"}) {
		t.Fatal("privileges")
	}
	rootHost := &container.HostConfig{CapDrop: root.capDrop(), SecurityOpt: root.securityOpt()}
	plainHost := &container.HostConfig{CapDrop: plain.capDrop(), SecurityOpt: plain.securityOpt()}
	if !root.privilegesMatch(rootHost) || root.privilegesMatch(plainHost) || plain.privilegesMatch(rootHost) || !plain.privilegesMatch(plainHost) {
		t.Fatal("privilegesMatch")
	}
	// The engine stores named capabilities as CAP_<NAME>; an inspected
	// root container must still match (lab 2026-11-29: verifying hung).
	if !root.privilegesMatch(&container.HostConfig{CapDrop: []string{"CAP_NET_RAW", "CAP_MKNOD"}}) {
		t.Fatal("inspected CAP_ names did not match")
	}
	if root.privilegesMatch(&container.HostConfig{CapDrop: []string{"CAP_MKNOD"}}) || root.privilegesMatch(&container.HostConfig{CapDrop: []string{"CAP_MKNOD", "CAP_NET_RAW", "CAP_CHOWN"}}) {
		t.Fatal("different capability set matched")
	}
	rootHost.CapAdd = []string{"SYS_ADMIN"}
	if root.privilegesMatch(rootHost) {
		t.Fatal("cap_add accepted")
	}
}

// UID 0 is a valid process user only in root mode, and only as 0:0.
func TestProcessRootUser(t *testing.T) {
	p := Process{ImageID: "sha256:" + strings.Repeat("a", 64), Command: []string{"sh"}, User: RootUser}
	if p.Validate() == nil {
		t.Fatal("root user outside root mode")
	}
	p.Root = true
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.User = "0:1000"
	if p.Validate() == nil {
		t.Fatal("0:1000 in root mode")
	}
}
