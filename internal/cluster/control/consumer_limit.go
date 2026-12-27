// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// ConsumerLimitError is a server whose network connections would exceed a
// limit: the node's own (Tenant "") or a tenant's on it. It is an
// ErrCatalog, so a verdict that carries it reads as before.
type ConsumerLimitError struct {
	Tenant, Node  string
	Needed, Limit int
}

// Code is the stable name of the refusal.
func (e *ConsumerLimitError) Code() string {
	if e.Tenant != "" {
		return "CONSUMER_TENANT_LIMIT"
	}
	return "CONSUMER_NODE_LIMIT"
}

func (e *ConsumerLimitError) Error() string {
	whose, raise := "node", "sfcli node quota set "+e.Node+" --consumers N"
	if e.Tenant != "" {
		whose, raise = "tenant "+e.Tenant, "sfcli tenant quota set "+e.Tenant+" "+e.Node+" --cpu C --memory M --consumers N"
	}
	return fmt.Sprintf("network connections on %s: %d needed, %s limit %d (%s); a system administrator raises it with '%s'", e.Node, e.Needed, whose, e.Limit, e.Code(), raise)
}

func (e *ConsumerLimitError) Unwrap() error { return ErrCatalog }

// ConsumerWaits says which connection limit keeps the servers of an
// unfinished app from letting its new parts start; none when there is room.
func (p Policy) ConsumerWaits(s state.State, tenant, app string) []string {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return nil
	}
	entry, ok := apps.entries[appKey(tenant, app)]
	if !ok {
		return nil
	}
	if e, ok := entry.Inventory.Execution(); !ok || e.Status() == "Succeeded" || e.Status() == "Closed" {
		return nil
	}
	shared, err := p.readOnlyProjection(s)
	if err != nil {
		return nil
	}
	projected := p.readProjection(*shared)
	seen := map[string]bool{}
	var out []string
	for _, goal := range projected.Goals {
		if goal.Goal.Tenant != tenant || goal.Goal.App != app || seen[goal.Goal.Node] {
			continue
		}
		seen[goal.Goal.Node] = true
		var full *ConsumerLimitError
		if errors.As(admitIngressConsumers(projected, deployment.GoalResources{Goal: goal.Goal}), &full) {
			out = append(out, full.Error())
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
