// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// The node job books' stored JSON must not change when they move onto
// NodeJobs (R18 S4): web, CLI and replay read these bytes.
func TestNodeJobBooksKeepStoredShape(t *testing.T) {
	cluster := [32]byte{1}
	cases := map[string]any{
		"compact":     Compactions{Schema: 1, Cluster: cluster, Revision: 3, Records: []CompactRecord{{AcceptedIndex: 7, At: 5}}},
		"image-cache": ImageCacheJobs{Schema: 1, Cluster: cluster, Revision: 3, Records: []ImageCacheRecord{{Operation: "op", State: "queued", Revision: 1, At: 5}}},
		"tunnel":      TunnelReconnections{Schema: 1, Cluster: cluster, Revision: 3, Records: []TunnelRecord{{Operation: "op", State: "done", Revision: 2, At: 5, Result: &TunnelResult{}}}},
		"registry":    RegistryMaintenanceJobs{Schema: 1, Cluster: cluster, Revision: 3, Records: []RegistryMaintenanceRecord{{State: "unknown", Revision: 1, At: 5}}},
		"empty":       ImageCacheJobs{Schema: 1, Cluster: cluster},
	}
	for name, v := range cases {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if got, want := hex.EncodeToString(sum[:]), nodeJobGolden[name]; got != want {
			t.Errorf("%s: stored shape changed (sha256 %s, want %s): %s", name, got, want, raw)
		}
	}
}

// nodeJobGolden are the sha256 of the shapes before the move.
var nodeJobGolden = map[string]string{
	"compact":     "394cd3b3fcbe3e76fc1b5c3b8ceca4791a9df9023233c019baf0f7fac9734c40",
	"image-cache": "8c19ae6dc9e51c53cdbbafa6d871f106a2c6b1b4b21cd6c274ff1cacaa65aba5",
	"tunnel":      "04c0da71a33eb67058343ef32cc333dc8141cf39b8aa4e1448b4505ae10a5a32",
	"registry":    "1140b5fc2a29eaddf226eec61295670756600c571903d14e6fbac64f20813413",
	"empty":       "3832972ffa73f49e5dad034cfd2cdebebd02f6e0dacdab08b3a935cfeb976b93",
}
