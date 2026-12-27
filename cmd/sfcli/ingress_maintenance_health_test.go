// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestMaintenanceStandInCheck(t *testing.T) {
	target := tree.Target{Kind: tree.TargetApp, Name: "notice", Service: "web", Port: 8080}
	for _, tc := range []struct {
		name          string
		health        userauth.StandIn
		force         bool
		refused, warn string
	}{
		{name: "healthy", health: userauth.StandIn{Nodes: []string{"a", "b"}}},
		{name: "no node has it", health: userauth.StandIn{Nodes: []string{"a", "b"}, Missing: []string{"a", "b"}}, refused: "{node: NODE, gateway: none, service: web, port: 8080}"},
		{name: "some lack it", health: userauth.StandIn{Nodes: []string{"a", "b"}, Missing: []string{"b"}}, warn: "has no instance on b"},
		{name: "unhealthy", health: userauth.StandIn{Nodes: []string{"a"}, Unhealthy: []string{"a"}}, refused: "--force"},
		{name: "forced", health: userauth.StandIn{Nodes: []string{"a"}, Unhealthy: []string{"a"}}, force: true, warn: "no healthy backend on a"},
		{name: "unknown", health: userauth.StandIn{Nodes: []string{"a"}, Unknown: []string{"a"}}, warn: "is unknown"},
	} {
		var out bytes.Buffer
		err := checkStandIn(&cli.Context{Err: &out}, tc.health, target, tc.force)
		if (err != nil) != (tc.refused != "") || err != nil && !strings.Contains(err.Error(), tc.refused) {
			t.Errorf("%s: error %v", tc.name, err)
		}
		if !strings.Contains(out.String(), tc.warn) || tc.warn == "" && out.Len() != 0 {
			t.Errorf("%s: warnings %q", tc.name, out.String())
		}
	}
}
