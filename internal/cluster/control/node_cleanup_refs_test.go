// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"sort"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// nodeRefsKept are the books that keep naming a removed server, its id or
// one of its keys, after every cleanup is done, and why. A record outside
// them that still names the server is one no cleanup section lets go
// (nodeCleanupSections): register a section for its book, or add the book
// here with the reason it keeps the record on purpose.
var nodeRefsKept = map[string]string{
	"control/members/":       "the directory keeps a removed server's entry: its history and the name it had",
	"control/node-cleanups/": "the cleanup book records what each cleanup let go",
	"control/volumes/":       "volume data and its record stay until an explicit adopt",
	"workload/volume/":       "volume data and its record stay until an explicit adopt",
	"control/registries/":    "a registry's spec keeps its node until an explicit adopt; its run is closed",
	"control/resources/":     "quota limits and storage roots follow the node name",
	"control/apps/":          "a retired app's history says where its tasks ran",
	"control/access/":        "a tenant's placement lists the nodes it may use; the administrator edits it",
}

// nodeRefs lists the state keys whose record still names the server id or
// one of its keys (hex or base64).
func nodeRefs(s state.State, id string, key ed25519.PublicKey) []string {
	needles := []string{id, hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key)}
	var out []string
	for k, o := range s.RangeObjects("") {
		for _, n := range needles {
			if o.Present && strings.Contains(o.Value, n) {
				out = append(out, k)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// requireOnlyKeptNodeRefs fails on a record that names the removed server
// id (or one of its keys) outside nodeRefsKept, once its cleanups are done.
func requireOnlyKeptNodeRefs(t *testing.T, s state.State, id string, key ed25519.PublicKey) {
	t.Helper()
	for _, k := range nodeRefs(s, id, key) {
		kept := false
		for prefix := range nodeRefsKept {
			kept = kept || strings.HasPrefix(k, prefix)
		}
		if !kept {
			t.Errorf("%s still names removed server %s after its cleanup: register a node cleanup section for its book, or add it to nodeRefsKept with the reason", k, id)
		}
	}
}
