// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"strings"
)

type ingressDependencies struct{ r *Runtime }

func (d ingressDependencies) dependency(ctx context.Context, b ingress.BackendSpec) (key string, generation uint64, local bool, err error) {
	return d.managedDependency(ctx, b)
}
func (d ingressDependencies) Acquire(ctx context.Context, b ingress.BackendSpec, consumer string) error {
	if !strings.HasPrefix(consumer, "ingress/") {
		return reconcile.ErrLease
	}
	key, gen, local, err := d.dependency(ctx, b)
	if err != nil {
		return fmt.Errorf("ingress backend %s network binding: %w", b.Task, err)
	}
	owner, err := d.dependencyOwner(ctx, key, gen)
	if err != nil {
		return err
	}
	if local {
		if owner.network == nil {
			return reconcile.ErrLease
		}
		_, err = owner.network.Acquire(ctx, key, consumer, gen)
		if err != nil {
			return fmt.Errorf("ingress backend %s Bridge %s generation %d consumer: %w", b.Task, key, gen, err)
		}
		return nil
	}
	if owner.tunnel == nil {
		return reconcile.ErrLease
	}
	// Only the path to the backend's server matters: a path to another
	// server that is not open yet never holds this backend.
	ready := owner.tunnel.Ready
	if b.Node != "" {
		ready = func(key string) error { return owner.tunnel.ReadyTo(key, b.Node) }
	}
	if err = ready(key); err != nil {
		return fmt.Errorf("ingress backend %s on %q TUN %s: %w", b.Task, b.Node, key, err)
	}
	if _, err = owner.tunnel.manager.BorrowDependency(ctx, key, consumer, gen); err != nil {
		return fmt.Errorf("ingress backend %s TUN %s borrow: %w", b.Task, key, err)
	}
	return nil
}
func (d ingressDependencies) Release(ctx context.Context, b ingress.BackendSpec, consumer string) error {
	if !strings.HasPrefix(consumer, "ingress/") {
		return reconcile.ErrLease
	}
	// A backend's Task may already have closed or changed generation. Return
	// the exact original native journal pin, never resolve its replacement's
	// current Task/network and accidentally release that newer dependency.
	for _, owner := range d.r.physicalOwners() {
		if owner.network != nil {
			for _, key := range owner.network.Keys() {
				if err := ctx.Err(); err != nil {
					return err
				}
				record, err := owner.network.View(key)
				if err != nil {
					return err
				}
				if pin, held := record.Consumers[consumer]; held {
					if err := owner.network.Return(network.BridgeLease{Key: key, Consumer: consumer, Pin: pin}); err != nil {
						return err
					}
				}
			}
		}
		if owner.tunnel != nil {
			for _, key := range owner.tunnel.manager.Keys() {
				if err := ctx.Err(); err != nil {
					return err
				}
				record, err := owner.tunnel.manager.View(key)
				if err != nil {
					return err
				}
				if pin, held := record.Consumers[consumer]; held {
					if err := owner.tunnel.manager.Return(network.TunnelLease{Key: key, Consumer: consumer, Pin: pin}); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
