// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"encoding/hex"
	"reflect"
	"testing"
)

func TestCheckerSourceUsesExactTenantRevision(t *testing.T) {
	ref := NamedReference{Name: "ready-file", Revision: 3}
	named := []NamedSource{{Tenant: "tenant", Ref: ref, Digest: hashText("ready-file-source"), SDK: 1, Active: true}}
	scripts := map[string]Script{
		"inline": {Source: "export default async function check() {}\n"},
		"named":  {Ref: &ref},
	}
	selected, err := ResolveScripts("tenant", scripts, named)
	content := inlineContentDigest(scripts["inline"].Source)
	if err != nil || selected["named"].Ref.Revision != 3 || selected["named"].Digest != hashText("ready-file-source") || selected["inline"].Digest != hex.EncodeToString(content[:]) {
		t.Fatal("frozen reference", selected, err)
	}
	ref.Revision++
	if selected["named"].Ref.Revision != 3 {
		t.Fatal("caller mutated original selection")
	}
	d, err := scripts["inline"].Descriptor("tenant")
	if err != nil || d.ContentDigest() != content {
		t.Fatal("inline descriptor", err)
	}
	if _, err := (Script{Ref: &NamedReference{Name: "named", Revision: 1}}).Descriptor("tenant"); err == nil {
		t.Fatal("named script produced an inline descriptor")
	}
}

func TestCheckerNamedSourceNeverFallsBackToOtherTenantRevisionOrMode(t *testing.T) {
	ref := NamedReference{Name: "ready-file", Revision: 3}
	good := NamedSource{Tenant: "tenant", Ref: ref, Digest: hashText("ready-file-source"), SDK: 1, Active: true}
	for _, named := range [][]NamedSource{
		nil,
		{{Tenant: "other", Ref: ref, Digest: good.Digest, SDK: 1, Active: true}},
		{{Tenant: "tenant", Ref: NamedReference{Name: ref.Name, Revision: 4}, Digest: good.Digest, SDK: 1, Active: true}},
		{{Tenant: "tenant", Ref: ref, Digest: good.Digest, SDK: 1, Active: false}},
		{{Tenant: "tenant", Ref: ref, Digest: good.Digest, SDK: 2, Active: true}},
		{good, good},
	} {
		original := map[string]Script{"ref": {Ref: &ref}}
		before := ref
		if got, err := ResolveScripts("tenant", original, named); err == nil || got != nil || !reflect.DeepEqual(ref, before) {
			t.Fatal("missing/revoked reference adopted or mutated", got, err)
		}
	}
	for _, script := range []Script{{}, {Source: "package checker", Ref: &ref}} {
		if _, err := ResolveScripts("tenant", map[string]Script{"invalid": script}, []NamedSource{good}); err == nil {
			t.Fatal("ambiguous source/ref accepted")
		}
	}
}
