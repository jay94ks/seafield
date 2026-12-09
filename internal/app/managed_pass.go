// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/network"
)

// Owner reports may finish a pass before its DNS tail. A successful report is
// still progress, but cannot starve the live prerequisite required by Start.
// The callbacks below are the existing Runtime paths, not alternate effects.
//
// An owner pass that failed on a kernel readback (network.ErrKernelOwnership)
// does not stop the workloads (lab 2026-12-01: one network's kernel readback
// failed for an hour and no Task on that server was observed or measured).
// The DNS prerequisite and the workloads still run, and the owner failure is
// reported with theirs at the end. A Task that needs what failed waits on its
// own: a container joins a network only through the consumer admission, which
// checks that network and the tenant isolation itself (network_consumers.go).
// Any other owner failure (journal, store, result collection) still stops the
// pass: it grants no metadata progress, also when it is joined with a
// kernel readback failure (kernelReadbackOnly).
func reconcileManagedPass(ctx context.Context, owners func() (dnsVisited bool, err error), dns, workloads func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dnsVisited, ownerErr := owners()
	if ownerErr != nil {
		ownerErr = fmt.Errorf("app owner reconciliation: %w", ownerErr)
		if !kernelReadbackOnly(ownerErr) {
			return ownerErr
		}
		dnsVisited = false
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(ownerErr, err)
	}
	if !dnsVisited {
		if err := dns(); err != nil {
			return errors.Join(ownerErr, fmt.Errorf("app DNS prerequisite reconciliation: %w", err))
		}
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(ownerErr, err)
	}
	return errors.Join(ownerErr, workloads())
}

// kernelReadbackOnly reports whether every cause in err is a kernel readback
// failure. errors.Is is not enough: a joined error matches when any one cause
// does, so a journal or store failure joined with a kernel one would pass.
// errors.Join(cause, ErrKernelOwnership), with the sentinel itself as a direct
// cause, is the network package's tag for one kernel failure and its cause.
func kernelReadbackOnly(err error) bool {
	switch e := err.(type) {
	case nil:
		return false
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		for _, cause := range causes {
			if cause == network.ErrKernelOwnership {
				return true
			}
		}
		for _, cause := range causes {
			if !kernelReadbackOnly(cause) {
				return false
			}
		}
		return len(causes) > 0
	}
	if err == network.ErrKernelOwnership {
		return true
	}
	return kernelReadbackOnly(errors.Unwrap(err))
}
