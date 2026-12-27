// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"math/rand/v2"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// twoRoutes is a resumable pair on two attachments of the given delays, each
// taking 64 KiB at a time, the first being the quicker to the scheduler.
func twoRoutes(t *testing.T, first, second time.Duration) (*Path, []*route, func()) {
	t.Helper()
	routes := []*route{
		{rng: rand.New(rand.NewPCG(1, 1)), delay: first},
		{rng: rand.New(rand.NewPCG(1, 2)), delay: second},
	}
	config := Config{Budget: NewBudget(16 << 20), Lost: func(uint64) {}, Link: func(attachment uint64) (time.Duration, int64) {
		return 2 * routes[attachment-1].delay, 64 << 10
	}}
	a := NewPath(config)
	config.Odd, config.Answers, config.Accept = true, true, serveEcho
	b := NewPath(config)
	var running sync.WaitGroup
	for i, r := range routes {
		attachment, held := uint64(i+1), a.Held()
		for _, end := range []*Path{b, a} {
			if err := end.Join(attachment, held); err != nil {
				t.Fatal(err)
			}
		}
		for _, class := range []Class{Control, Ordinary, Realtime} {
			ax, by := r.stream(&running)
			if _, err := b.AttachAt(attachment, class, by, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := a.AttachAt(attachment, class, ax, nil); err != nil {
				t.Fatal(err)
			}
		}
		if len(held) == 0 {
			a.Resume()
		}
	}
	return a, routes, func() {
		time.Sleep(time.Minute)
		a.Close()
		b.Close()
		for _, r := range routes {
			r.cut()
		}
		running.Wait()
	}
}

func transfer(t *testing.T, a *Path, size int) time.Duration {
	t.Helper()
	c := open(t, a, "x")
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Hour))
	start := time.Now()
	if err := roundTrip(c, randomBytes(size), nil); err != nil {
		t.Fatal(err)
	}
	return time.Since(start)
}

func TestALargeBodyUsesBothPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, routes, end := twoRoutes(t, 20*time.Millisecond, 30*time.Millisecond)
		defer end()
		var before [2]int64
		for i, r := range routes {
			before[i] = r.carried.Load()
		}
		transfer(t, a, 4<<20)
		for i, r := range routes {
			if n := r.carried.Load() - before[i]; n < 512<<10 {
				t.Errorf("path %d carried %d bytes of 8 MiB", i+1, n)
			}
		}
	})
}

func TestAShortRequestKeepsTheQuickerPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, routes, end := twoRoutes(t, 5*time.Millisecond, 2*time.Second)
		defer end()
		before := routes[1].carried.Load()
		if took := transfer(t, a, 8<<10); took > time.Second {
			t.Error("took", took)
		}
		// Credit and acknowledgements travel on the first path too.
		if n := routes[1].carried.Load() - before; n != 0 {
			t.Error("the slower path carried", n)
		}
	})
}

// A path that turns out far slower than it claims does not set the pace: what
// waits on it is sent again on the other.
func TestAHeldUpPieceIsSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, routes, end := twoRoutes(t, 10*time.Millisecond, 15*time.Millisecond)
		defer end()
		routes[1].mu.Lock()
		routes[1].extra = 30 * time.Second
		routes[1].mu.Unlock()
		if took := transfer(t, a, 1<<20); took > 15*time.Second {
			t.Error("took", took)
		} else {
			t.Log("took", took)
		}
	})
}
