// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/live"
)

func TestBuildSlotsAreNotTakenTwice(t *testing.T) {
	held := map[string]bool{"build-slot/shop/1": true}
	var fail error
	released := 0
	s := &buildSlots{mine: map[string]bool{},
		acquire: func(_ context.Context, resource string) error {
			if fail != nil {
				return fail
			}
			if held[resource] {
				return live.ErrHeld
			}
			return nil
		},
		release: func(context.Context, string) error { released++; return nil },
	}
	ctx := context.Background()
	first, ok, err := s.claim(ctx, "shop", 3)
	if !ok || err != nil || !s.mine["build-slot/shop/0"] {
		t.Fatal(ok, err, s.mine)
	}
	// Slot 1 is another node's.
	if _, ok, err = s.claim(ctx, "shop", 3); !ok || err != nil || !s.mine["build-slot/shop/2"] {
		t.Fatal(ok, err, s.mine)
	}
	if _, ok, err = s.claim(ctx, "shop", 3); ok || err != nil {
		t.Fatal("a fourth slot", err)
	}
	first()
	if released != 1 || s.mine["build-slot/shop/0"] {
		t.Fatal(released, s.mine)
	}
	// A grant that was not answered is released.
	fail = errors.New("no quorum")
	if _, ok, err = s.claim(ctx, "shop", 3); ok || err == nil || released != 2 || s.mine["build-slot/shop/0"] {
		t.Fatal(ok, err, released, s.mine)
	}
}

// Every slot of the node's tenants is released before new builds start, until
// each release is answered; another node's slot stays.
func TestReleaseBuildSlotsAsksUntilAnswered(t *testing.T) {
	var released []string
	calls := 0
	ok := releaseBuildSlots(context.Background(), func(_ context.Context, resource string) error {
		if calls++; calls == 1 {
			return errors.New("no leader yet")
		}
		if resource == "build-slot/shop/1" {
			return live.ErrNotHolder
		}
		released = append(released, resource)
		return nil
	}, func() ([]string, error) { return []string{"shop"}, nil }, time.Millisecond)
	if !ok || len(released) != maxBuildSlots-1 || released[0] != "build-slot/shop/0" || released[1] != "build-slot/shop/2" {
		t.Fatal(ok, released)
	}
	ended, stop := context.WithCancel(context.Background())
	stop()
	if releaseBuildSlots(ended, nil, func() ([]string, error) { return nil, errors.New("no state") }, time.Minute) {
		t.Fatal("released after the end")
	}
}

func TestFolderVerdictOnAnOldStateRevokesNothing(t *testing.T) {
	refused := errors.New("refused")
	if blocked, allowed, err := folderVerdict(false, true, refused); err == nil || allowed || blocked != "" {
		t.Fatal(blocked, allowed, err)
	}
	if blocked, _, err := folderVerdict(true, true, refused); blocked != "TIMEOUT" || err != nil {
		t.Fatal(blocked, err)
	}
	if _, allowed, err := folderVerdict(false, false, refused); allowed || err != nil {
		t.Fatal(allowed, err)
	}
	if _, allowed, err := folderVerdict(false, false, nil); !allowed || err != nil {
		t.Fatal(allowed, err)
	}
}
