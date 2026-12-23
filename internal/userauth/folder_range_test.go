// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"math/rand"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/imagebuild"
)

func TestZIPRangesContinueFromWhatTheBuilderHolds(t *testing.T) {
	for name, relayed := range map[string]bool{"direct": false, "relayed": true} {
		t.Run(name, func(t *testing.T) {
			f := newFolderCluster(t, relayed)
			const mib = imagebuild.FolderPieceBytes
			body := make([]byte, 3*mib+5)
			rand.New(rand.NewSource(7)).Read(body)
			size := int64(len(body))
			send := func(offset, length int64, data bool) int64 {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				r := ZIPRange{Size: size, Digest: sha256.Sum256(body), Offset: offset, Length: length}
				if data {
					r.Data = bytes.NewReader(body[offset : offset+length])
				}
				sent, err := f.client.SendZIPRange(ctx, f.peer, f.session, FolderBuildBegin{Tenant: "tenant", ID: "web-1", Context: "source", Node: "node-a"}, r)
				if err != nil {
					t.Fatal(err)
				}
				return sent.Held
			}
			for _, step := range []struct {
				offset, length int64
				data           bool
				held           int64
			}{
				{0, 0, false, 0},
				{2 * mib, mib, true, 0},             // beyond what is held
				{0, mib + mib/2, true, mib},         // the half piece is left
				{0, 0, false, mib},                  // asking moves nothing
				{0, 2 * mib, true, 2 * mib},         // the held part is skipped
				{2 * mib, size - 2*mib, true, size}, // to the end
				{0, mib, true, size},
			} {
				if held := send(step.offset, step.length, step.data); held != step.held {
					t.Fatalf("%+v: held %d", step, held)
				}
			}
		})
	}
}
