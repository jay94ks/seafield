// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
)

// abandonedReleaseWaits says why the release of a removed server's addresses
// would be refused: every one is fenced, and a DNS of a server still in the
// cluster has one open. Empty: send the report.
func (r *Runtime) abandonedReleaseWaits(v cluster.View, apps control.Apps, allocations []network.Allocation) (string, error) {
	a, _, known := apps.NetworkDNS(r.Identity.Public)
	if !known {
		return "", nil
	}
	book, err := r.controlPolicy.NodeCleanups(v.State)
	if err != nil {
		return "", err
	}
	cleaned := r.controlPolicy.CleanedKey(v.State)
	for _, alloc := range allocations {
		fence, fenced := a.AddressRetirement(alloc)
		if !fenced {
			return "", nil
		}
		if _, err := a.ReleaseAbandoned(alloc, book.Revision, cleaned, time.Now().Unix()); err != nil {
			return fmt.Sprintf("the address %s of generation %d waits for the DNS of %s to close", alloc.Address, alloc.Generation, openConsumers(a, fence, cleaned)), nil
		}
	}
	return "", nil
}

// openConsumers names the servers still in the cluster whose DNS has not
// closed what fence waits for.
func openConsumers(a services.Authority, fence services.ReferenceRetirement, cleaned func([32]byte) bool) string {
	var out []string
	for _, need := range fence.Required {
		closed := slices.ContainsFunc(fence.Closures, func(p services.ReferenceClose) bool { return p.Consumer == need.Consumer })
		c, ok := a.ReferenceConsumer(need.Consumer)
		if ok && !closed && !cleaned(c.Local.Owner) && !slices.Contains(out, c.Local.Node) {
			out = append(out, c.Local.Node)
		}
	}
	if len(out) == 0 {
		return "its consumers"
	}
	return strings.Join(out, ", ")
}
