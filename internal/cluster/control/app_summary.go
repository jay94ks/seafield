// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
)

// Summary row flags.
const (
	summaryStandalone uint16 = 1 << iota
	summaryDown
	summarySyncing
	summaryRetiring
	summaryDelivery
)

// maxSummaryBytes bounds one encoded summary row before the per-node part.
const maxSummaryBytes = 512

// appSummary is the small, bounded row whole-book loops read in place of the
// full app. It carries only what those loops decide on (names, owners, nodes,
// counts, digests and flags); Inventory, Versions and the claim bodies stay in
// the app's own object and are loaded one app at a time when a loop needs them.
type appSummary struct {
	Tenant string
	App    string
	// Standalone is the standalone name, empty for an ordinary app.
	Standalone string `json:",omitempty"`
	Flags      uint16 `json:",omitempty"`
	// Nodes are the sorted node keys the app's claims touch, so a per-node
	// work list loads only the apps that name its node.
	Nodes []string `json:",omitempty"`
	// Claims and Versions are counts, never the bodies.
	Claims   uint32
	Versions uint32 `json:",omitempty"`
	// Origin is the registration digest (appRegistrationDigest).
	Origin [32]byte
	// Revision is the Inventory revision: a row is stale when it differs.
	Revision uint64
}

func summarize(e appEntry) appSummary {
	scope := e.Inventory.Scope()
	s := appSummary{Tenant: scope.Tenant, App: scope.App, Origin: appRegistrationDigest(e.Origin), Versions: uint32(len(e.Versions)), Revision: e.Inventory.Revision()}
	if e.Standalone != nil {
		s.Flags |= summaryStandalone
		s.Standalone = e.Standalone.Name
	}
	if e.Down != nil {
		s.Flags |= summaryDown
	}
	if e.PendingSync != nil {
		s.Flags |= summarySyncing
	}
	if _, retiring := e.Inventory.Retirement(); retiring {
		s.Flags |= summaryRetiring
	}
	if e.Delivery != nil {
		s.Flags |= summaryDelivery
	}
	claims := e.readClaims()
	s.Claims = uint32(len(claims))
	for _, c := range claims {
		if c.Step.Node != "" {
			s.Nodes = append(s.Nodes, c.Step.Node)
		}
	}
	slices.Sort(s.Nodes)
	s.Nodes = slices.Compact(s.Nodes)
	return s
}

// touches reports whether the app has a claim on the node.
func (s appSummary) touches(node string) bool {
	_, ok := slices.BinarySearch(s.Nodes, node)
	return ok
}
