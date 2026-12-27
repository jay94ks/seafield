// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func staleUpload(t *testing.T, s *Store, repo string, age time.Duration) string {
	t.Helper()
	ctx := context.Background()
	u, err := s.Blobs.Begin(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Blobs.Append(ctx, repo, u.ID, 0, 4, bytes.NewReader([]byte("part"))); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err = os.Chtimes(s.Blobs.path+"/uploads/"+u.ID, at, at); err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestGCDropsOnlyAbandonedUploads(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ages  []time.Duration
		left  int
		stops bool
	}{
		"23 hours":         {ages: []time.Duration{23 * time.Hour}, left: 1, stops: true},
		"25 hours":         {ages: []time.Duration{25 * time.Hour}},
		"one stale of two": {ages: []time.Duration{25 * time.Hour, time.Minute}, left: 1, stops: true},
		"a time ahead":     {ages: []time.Duration{-25 * time.Hour}, left: 1, stops: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _, _, _, _, _, _ := nativeImageFixture(t)
			defer s.Close()
			var ids []string
			for _, age := range c.ages {
				ids = append(ids, staleUpload(t, s, "pending/app", age))
			}
			_, err := s.GarbageCollect(ctx, GCRequest{Operation: "collect", Authority: "registry.example"}, allowNativeImage)
			if c.stops != errors.Is(err, ErrUploadsInProgress) || !c.stops && err != nil {
				t.Fatal(err)
			}
			left := 0
			for _, id := range ids {
				if _, err := s.Blobs.Status(ctx, "pending/app", id); err == nil {
					left++
				}
			}
			if left != c.left {
				t.Fatal("uploads left", left)
			}
		})
	}
}

// A stop between the record and the file of a drop is finished at start.
func TestAbandonedUploadDropIsRecovered(t *testing.T) {
	f := newBlobFixture(t, smallBlobLimits())
	ctx := context.Background()
	u, err := f.b.Begin(ctx, "team/app")
	if err != nil {
		t.Fatal(err)
	}
	record := f.b.uploads[u.ID]
	record.Phase = "canceling"
	if err = f.b.writeUpload(record); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	if _, kept := f.b.uploads[u.ID]; kept {
		t.Fatal("canceled record kept")
	}
}
