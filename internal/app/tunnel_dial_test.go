// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"

	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestPassWaitsForAnAbsentPeerOnce(t *testing.T) {
	dials, gone, other := passDials{}, sfcp.Identity{1}, sfcp.Identity{2}
	failure := errors.New("no answer")
	calls := map[sfcp.Identity]int{}
	open := func(p sfcp.Identity, err error) func() (*sfcp.Session, error) {
		return func() (*sfcp.Session, error) { calls[p]++; return nil, err }
	}
	for range 4 {
		if _, err := dials.dial(gone, open(gone, failure)); err != failure {
			t.Fatal(err)
		}
		if _, err := dials.dial(other, open(other, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if calls[gone] != 1 || calls[other] != 4 {
		t.Fatalf("dials: %v", calls)
	}
}

// A session that is still open and answers nothing is waited for once; a
// refusal of one network does not stop the others.
func TestPassWaitsForASilentOpenSessionOnce(t *testing.T) {
	silent, refusing, lost := sfcp.Identity{1}, sfcp.Identity{2}, sfcp.Identity{3}
	dials, calls := passDials{}, map[sfcp.Identity]int{}
	network := func(peer sfcp.Identity, answer func(context.Context) error) {
		if _, err := dials.dial(peer, func() (*sfcp.Session, error) { return nil, nil }); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		calls[peer]++
		dials.called(ctx, peer, answer(ctx))
	}
	began := time.Now()
	for range 3 {
		network(silent, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
		network(refusing, func(context.Context) error { return sfcp.ErrAdmission })
		network(lost, func(context.Context) error { return fmt.Errorf("call: %w", &quic.IdleTimeoutError{}) })
	}
	if calls[silent] != 1 || calls[refusing] != 3 || calls[lost] != 1 {
		t.Fatalf("calls: %v", calls)
	}
	if took := time.Since(began); took > 500*time.Millisecond {
		t.Fatal("waited ", took)
	}
	if _, err := dials.dial(silent, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
