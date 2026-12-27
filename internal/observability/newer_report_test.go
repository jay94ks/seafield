// SPDX-License-Identifier: Apache-2.0

package observability

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

// A report with fields this build does not know is read, and its signature
// still covers every byte of it.
func TestReportOfANewerBuildIsRead(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{63}, 32))
	r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(key.Public().(ed25519.PublicKey)), Index: 2, At: 1000, Host: &Host{Version: "1", CPUCapacity: 2e9, ModuleReady: true}}
	plain, _ := json.Marshal(r)
	// what a newer build signs: the same report with one more field, nested
	newer := strings.Replace(string(plain), `"ModuleReady":true`, `"ModuleReady":true,"Later":{"A":"b"}`, 1)
	signature := ed25519.Sign(key, append([]byte("sfc-node-observation-1\x00"), newer...))
	encoded, _ := json.Marshal(signature)
	raw := []byte(strings.Replace(newer, `"Signature":null`, `"Signature":`+string(encoded), 1))
	got, err := Decode(raw)
	if err != nil || got.Source() != "host" || !got.Valid() {
		t.Fatal("a newer report is refused", err)
	}
	for name, bad := range map[string]string{
		"unknown field changed": strings.Replace(string(raw), `"A":"b"`, `"A":"c"`, 1),
		"known field changed":   strings.Replace(string(raw), `"Version":"1"`, `"Version":"2"`, 1),
		"field after signature": strings.TrimSuffix(string(raw), "}") + `,"Z":"1"}`,
	} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}
