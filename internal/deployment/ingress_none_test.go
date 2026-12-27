// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A `gateway: none` line takes a node and a backend only, makes no slot and
// asks for no gateway.
func TestIngressLineWithoutAGateway(t *testing.T) {
	var d IngressDeclaration
	if err := yaml.Unmarshal([]byte("- {node: vps-1, gateway: none, service: notice, port: 8080}\n"), &d); err != nil {
		t.Fatal(err)
	}
	if d.Node != "vps-1" || len(d.Routes) != 1 || d.Routes[0].Gateway != GatewayNone || d.Routes[0].Host != "" {
		t.Fatal(d)
	}
	if external, local := ingressGateways(d); external || local {
		t.Fatal("asks for a gateway")
	}
	slots, err := ingressAutoSlots("t", "notice", "", d, true)
	if err != nil || len(slots) != 0 {
		t.Fatal(slots, err)
	}
	raw, err := yaml.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var again IngressDeclaration
	if err := yaml.Unmarshal(raw, &again); err != nil || len(again.Routes) != 1 {
		t.Fatal(string(raw), err)
	}
	for line, key := range map[string]string{
		"host: a.example":                "host",
		"path: /x":                       "path",
		"ports: [8443]":                  "ports",
		"aliases: [a]":                   "aliases",
		"weight: 1":                      "weight",
		"balance: {method: round-robin}": "balance",
		"limits: {timeout: 5s}":          "limits",
	} {
		err := yaml.Unmarshal([]byte("- {node: vps-1, gateway: none, service: notice, port: 8080, "+line+"}\n"), &d)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(line, err)
		}
	}
	for _, document := range []string{
		"- {gateway: none, service: notice, port: 8080}\n",
		"- {node: vps-1, gateway: none, service: notice, port: 8080}\n- {node: vps-1, gateway: none, service: notice, port: 8080}\n",
	} {
		if err := yaml.Unmarshal([]byte(document), &d); err == nil {
			t.Fatal(document)
		}
	}
}
