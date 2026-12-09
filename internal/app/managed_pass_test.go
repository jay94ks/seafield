// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

func TestManagedPassEarlyReportsCannotStarveDNSPrerequisite(t *testing.T) {
	for _, visited := range []bool{false, true} {
		var calls []string
		dnsReady := false
		for range 4 {
			err := reconcileManagedPass(context.Background(), func() (bool, error) {
				calls = append(calls, "owners")
				if visited {
					dnsReady = true
				}
				// Every pass may publish another valid owner report. There is
				// no promise that this stream will ever become quiescent.
				return visited, nil
			}, func() error {
				calls = append(calls, "dns")
				dnsReady = true
				return nil
			}, func() error {
				calls = append(calls, "workloads")
				if !dnsReady {
					t.Fatal("attempted Start without live DNS opportunity")
				}
				dnsReady = false
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		one := []string{"owners", "dns", "workloads"}
		if visited {
			one = []string{"owners", "workloads"}
		}
		var want []string
		for range 4 {
			want = append(want, one...)
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatal("missing prerequisite or duplicate DNS reconciliation", calls, want)
		}
	}
}

func TestManagedPassErrorsAndCancellationRetainTheirBoundary(t *testing.T) {
	for _, phase := range []string{"before", "owner-error", "after-owner", "dns-error", "after-dns", "workload-error"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			failure := errors.New("original boundary failure")
			var calls []string
			if phase == "before" {
				cancel()
			}
			err := reconcileManagedPass(ctx, func() (bool, error) {
				calls = append(calls, "owners")
				if phase == "owner-error" {
					return false, failure
				}
				if phase == "after-owner" {
					cancel()
				}
				return false, nil
			}, func() error {
				calls = append(calls, "dns")
				if phase == "dns-error" {
					return failure
				}
				if phase == "after-dns" {
					cancel()
				}
				return nil
			}, func() error { calls = append(calls, "workloads"); return failure })
			want := map[string][]string{
				"before": nil, "owner-error": {"owners"}, "after-owner": {"owners"},
				"dns-error": {"owners", "dns"}, "after-dns": {"owners", "dns"},
				"workload-error": {"owners", "dns", "workloads"},
			}[phase]
			cause := failure
			if ctx.Err() != nil {
				cause = context.Canceled
			}
			if !errors.Is(err, cause) || !reflect.DeepEqual(calls, want) {
				t.Fatal("lost original cause or crossed a failed/cancelled boundary", err, calls, want)
			}
		})
	}
}

// An owner pass that failed on a kernel readback reports its cause, and the
// DNS prerequisite and the workloads still run: one network's failure must
// not stop every Task's observation on the server.
func TestManagedPassOwnerFailureStillRunsWorkloads(t *testing.T) {
	owner, work := fmt.Errorf("%w: TUN x", network.ErrKernelOwnership), errors.New("work")
	var calls []string
	err := reconcileManagedPass(context.Background(), func() (bool, error) {
		calls = append(calls, "owners")
		return true, owner
	}, func() error { calls = append(calls, "dns"); return nil }, func() error { calls = append(calls, "workloads"); return work })
	if !errors.Is(err, owner) || !errors.Is(err, work) || !reflect.DeepEqual(calls, []string{"owners", "dns", "workloads"}) {
		t.Fatal(err, calls)
	}
	calls = nil
	err = reconcileManagedPass(context.Background(), func() (bool, error) {
		calls = append(calls, "owners")
		return false, owner
	}, func() error { calls = append(calls, "dns"); return work }, func() error { calls = append(calls, "workloads"); return nil })
	if !errors.Is(err, owner) || !errors.Is(err, work) || !reflect.DeepEqual(calls, []string{"owners", "dns"}) {
		t.Fatal("a failed DNS prerequisite must still hold Start", err, calls)
	}
}

// Only an owner failure whose every cause is a kernel readback lets the
// workloads run. A journal or store failure joined with one still stops the
// pass (review of #1485).
func TestManagedPassMixedOwnerFailureStopsWorkloads(t *testing.T) {
	kernel := fmt.Errorf("%w: TUN x", network.ErrKernelOwnership)
	tagged := errors.Join(errors.New("netlink: no such file"), network.ErrKernelOwnership)
	journal := errors.New("owner journal unavailable")
	for _, c := range []struct {
		name string
		err  error
		runs bool
	}{
		{"kernel", kernel, true},
		{"tagged", tagged, true},
		{"two kernel", errors.Join(kernel, fmt.Errorf("managed Bridge sources: %w", tagged)), true},
		{"plain", journal, false},
		{"kernel and journal", errors.Join(kernel, journal), false},
		{"tagged and journal", errors.Join(journal, tagged), false},
		{"wrapped mix", fmt.Errorf("route owners: %w", errors.Join(journal, kernel)), false},
		{"two %w", fmt.Errorf("%w; %w", kernel, journal), false},
	} {
		var calls []string
		err := reconcileManagedPass(context.Background(), func() (bool, error) {
			calls = append(calls, "owners")
			return false, c.err
		}, func() error { calls = append(calls, "dns"); return nil }, func() error { calls = append(calls, "workloads"); return nil })
		want := []string{"owners"}
		if c.runs {
			want = []string{"owners", "dns", "workloads"}
		}
		if !errors.Is(err, c.err) || !reflect.DeepEqual(calls, want) {
			t.Fatal(c.name, err, calls)
		}
	}
}
