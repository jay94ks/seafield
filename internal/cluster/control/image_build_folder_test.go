// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

func TestFolderBuildPlaceNeedsPolicyPermissionAndBuilder(t *testing.T) {
	f, _ := imageBuildFixture(t)
	judge := func(who, tenant, node string) string {
		index := f.s.Index()
		_, code := f.p.FolderBuildPlace(f.s, f.sessions[who], 2, tenant, node)
		if f.s.Index() != index {
			t.Fatal("judging wrote state")
		}
		return code
	}
	if got := judge("manager", "tenant", "node-a"); got != "ok" {
		t.Fatalf("manager: %s", got)
	}
	if got := judge("manager", "tenant", "node-b"); got != "not-builder" {
		t.Fatalf("other node: %s", got)
	}
	if got := judge("manager", "elsewhere", "node-a"); got != "denied" {
		t.Fatalf("other tenant: %s", got)
	}
	if got := judge("nobody", "tenant", "node-a"); got != "denied" {
		t.Fatalf("no session: %s", got)
	}
}
