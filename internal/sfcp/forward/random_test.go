// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"context"
	"flag"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var seeds = flag.Int("forward.seeds", 300, "schedules TestRandomPaths runs")

// route is one path between the two ends: its streams carry chunks late and
// unevenly, and all of them can be cut at once. Order within a stream and
// direction is kept, as a QUIC stream keeps it, so a lost packet shows as a
// late chunk.
type route struct {
	mu    sync.Mutex
	rng   *rand.Rand
	delay time.Duration
	// stall is the chance in 100 that a chunk waits for a retransmission.
	stall  int
	window int64
	ends   []net.Conn
	// extra delays data the sender does not know about; carried counts the
	// bytes taken on.
	extra   time.Duration
	carried atomic.Int64
}

func (r *route) lag() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.extra + r.delay/2 + time.Duration(r.rng.Int64N(int64(r.delay)))
	if r.rng.IntN(100) < r.stall {
		d += time.Duration(r.rng.IntN(2000)) * time.Millisecond
	}
	return d
}

// stream returns the two ends of one stream of the route.
func (r *route) stream(running *sync.WaitGroup) (io.ReadWriteCloser, io.ReadWriteCloser) {
	a, near := net.Pipe()
	far, b := net.Pipe()
	r.ends = append(r.ends, a, near, far, b)
	for _, way := range [][2]net.Conn{{near, far}, {far, near}} {
		from, to := way[0], way[1]
		type chunk struct {
			data []byte
			at   time.Time
		}
		// A write must not wait here: a goroutine waiting for a stream's
		// mutex behind it would hold the virtual clock.
		queue := make(chan chunk, 1<<14)
		running.Add(2)
		go func() {
			defer running.Done()
			defer close(queue)
			for {
				buf := make([]byte, 16<<10)
				n, err := from.Read(buf)
				if n > 0 {
					r.carried.Add(int64(n))
					queue <- chunk{buf[:n], time.Now().Add(r.lag())}
				}
				if err != nil {
					return
				}
			}
		}()
		go func() {
			defer running.Done()
			failed := false
			for c := range queue {
				if failed {
					continue
				}
				time.Sleep(time.Until(c.at))
				if _, err := to.Write(c.data); err != nil {
					failed = true
					_ = from.Close()
				}
			}
			_ = to.Close()
		}()
	}
	return a, b
}

func (r *route) cut() {
	for _, end := range r.ends {
		_ = end.Close()
	}
}

// schedule runs one seed: connections echo data both ways while up to paths
// routes between the ends change their delay, stall, die and come back. Every byte
// arrives once and in order, nothing stays reserved, and every goroutine ends
// (synctest fails the test otherwise).
func schedule(t *testing.T, seed uint64, paths int) {
	rng := rand.New(rand.NewPCG(seed, 1))
	budget := NewBudget(int64(64<<10) << rng.IntN(8))
	config := Config{Budget: budget, Window: 16 << 10, MaxWindow: 64 << 10, Lost: func(uint64) {}}
	routes := map[uint64]*route{}
	var routed sync.Mutex
	config.Link = func(attachment uint64) (time.Duration, int64) {
		routed.Lock()
		defer routed.Unlock()
		if r := routes[attachment]; r != nil {
			r.mu.Lock()
			defer r.mu.Unlock()
			return 2 * r.delay, r.window
		}
		return time.Second, 0
	}
	a := NewPath(config)
	config.Odd, config.Answers, config.Accept = true, true, serveEcho
	b := NewPath(config)
	var running sync.WaitGroup
	attachment := uint64(0)
	// add opens one more route. The answering end learns what the other still
	// holds; with nothing held the two ends resume.
	add := func() {
		held := a.Held()
		attachment++
		r := &route{rng: rand.New(rand.NewPCG(seed, attachment+1)), delay: time.Duration(1+rng.IntN(150)) * time.Millisecond, stall: rng.IntN(8), window: int64(1+rng.IntN(64)) << 10}
		routed.Lock()
		routes[attachment] = r
		routed.Unlock()
		for _, end := range []*Path{b, a} {
			if paths > 1 {
				if err := end.Join(attachment, held); err != nil {
					t.Fatal(seed, err)
				}
			}
		}
		for _, class := range []Class{Control, Ordinary, Realtime} {
			ax, by := r.stream(&running)
			// The route may be cut while its streams attach.
			if _, err := b.AttachAt(attachment, class, by, nil); err != nil {
				t.Fatal(seed, err)
			}
			if _, err := a.AttachAt(attachment, class, ax, nil); err != nil {
				t.Fatal(seed, err)
			}
		}
		if len(held) == 0 {
			a.Resume()
		}
	}
	add()

	var conns sync.WaitGroup
	for i := range 1 + rng.IntN(4) {
		data := make([]byte, 1+rng.IntN(120<<10))
		for j := range data {
			data[j] = byte(rng.Uint32())
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		c, _, err := a.Open(ctx, []byte("x"))
		cancel()
		if err != nil {
			t.Fatal(seed, i, err)
		}
		conns.Add(1)
		go func() {
			defer conns.Done()
			defer c.Close()
			if err := roundTrip(c, data, nil); err != nil {
				t.Error("seed", seed, "connection", i, err)
			}
		}()
	}
	done := make(chan struct{})
	go func() { conns.Wait(); close(done) }()
	for finished, events := false, 0; !finished; events++ {
		select {
		case <-done:
			finished = true
		case <-time.After(time.Duration(1+rng.IntN(400)) * time.Millisecond):
			live := slices.Sorted(maps.Keys(routes))
			one := live[rng.IntN(len(live))]
			switch {
			case events > 3000:
				t.Fatal("seed ", seed, " paths ", paths, " is stuck: ", a.Conns(), " and ", b.Conns(), " connections left")
			case events > 200:
				// The paths hold from here on, so every schedule ends.
				for _, r := range routes {
					r.mu.Lock()
					r.stall = 0
					r.mu.Unlock()
				}
			case rng.IntN(4) == 0:
				routes[one].cut()
				routed.Lock()
				delete(routes, one)
				routed.Unlock()
				time.Sleep(time.Duration(rng.IntN(500)) * time.Millisecond)
				if len(routes) == 0 || rng.IntN(2) == 0 {
					add()
				}
			case len(routes) < paths && rng.IntN(3) == 0:
				add()
			default:
				r := routes[one]
				r.mu.Lock()
				r.delay = time.Duration(1+rng.IntN(150)) * time.Millisecond
				r.stall = rng.IntN(30)
				r.mu.Unlock()
			}
		}
	}
	// Closes and their acknowledgements are still on the way.
	time.Sleep(time.Minute)
	idle(t, budget)
	a.Close()
	b.Close()
	for _, r := range routes {
		r.cut()
	}
	running.Wait()
}

func TestRandomPaths(t *testing.T) {
	for paths := 1; paths <= 3; paths++ {
		for seed := range uint64(*seeds) {
			synctest.Test(t, func(t *testing.T) { schedule(t, seed, paths) })
			if t.Failed() {
				t.Fatal("failed at seed", seed, "with paths", paths)
			}
		}
	}
}
