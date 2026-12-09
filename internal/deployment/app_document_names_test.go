// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"testing"
)

// An app.yaml that names its servers (x-sfc.node: node-a) is planned with
// the ids, and its retained document still matches the frozen plan, on
// compile and on decode, without the live name table (E4 install test:
// a name was refused as "user request: invalid").
func TestAppDocumentNamingServersMatchesItsPlan(t *testing.T) {
	f, input, ctx, _ := externalFixture(t)
	ids := map[string]string{}
	for name, s := range input.Services {
		if s.Sfc.Node == "" || len(s.Sfc.Nodes) > 0 {
			continue
		}
		ids[name] = s.Sfc.Node
		s.Sfc.Node = "edge-a"
		input.Services[name] = s
	}
	if len(ids) == 0 {
		t.Fatal("fixture places no service")
	}
	var id string
	for _, v := range ids {
		if id != "" && v != id {
			t.Skip("fixture spreads services over servers")
		}
		id = v
	}
	for name, v := range input.Volumes {
		if v.Sfc.Node == id {
			v.Sfc.Node = "edge-a"
			input.Volumes[name] = v
		}
	}
	ctx.NodeNames = map[string]string{"edge-a": id, "node-b": "00000000000000b2"}
	raw, err := marshalApp(input)
	if err != nil {
		t.Fatal(err)
	}
	b, err := CompileAppDocument(raw, f.c, ctx)
	if err != nil {
		t.Fatal("named document refused:", err)
	}
	for name := range ids {
		if got := b.d.Input.Services[name].Sfc.Node; got != id {
			t.Fatalf("service %s planned on %q, want id %q", name, got, id)
		}
	}
	// Accept recompiles the plan from its input (ids) and compares (E4
	// rerun 2026-12-08: refused as "the record changed").
	if err := b.ValidateCurrent(f.c, ctx); err != nil {
		t.Fatal("named document plan refused at accept:", err)
	}
	if len(b.d.NodeNames) != 1 || b.d.NodeNames["edge-a"] != id {
		t.Fatalf("frozen names %v: only the used name, with its id", b.d.NodeNames)
	}
	encoded, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if restored, err := DecodeBlueprint(encoded); err != nil || restored.Digest() != b.Digest() {
		t.Fatal("named document roundtrip", err)
	}
	for _, mutate := range []func(*blueprintRecord){
		func(d *blueprintRecord) { d.NodeNames = nil },
		func(d *blueprintRecord) { d.NodeNames["edge-a"] = "00000000000000b2" },
		func(d *blueprintRecord) { d.NodeNames[id] = id },
	} {
		var disk blueprintRecord
		if json.Unmarshal(encoded, &disk) != nil {
			t.Fatal("encoded fixture")
		}
		mutate(&disk)
		bad, _ := json.Marshal(disk)
		if _, err := DecodeBlueprint(bad); err == nil {
			t.Fatal("document names no longer match the frozen ids, yet accepted")
		}
	}
}
