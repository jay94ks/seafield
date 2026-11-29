// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// VaultQuery selects one page of a realm's Vault metadata. An empty Tenant
// is the cluster realm (ManageCluster).
type VaultQuery struct {
	Tenant string `json:",omitempty"`
	After  string `json:",omitempty"`
}

func (q VaultQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && len(q.After) <= 512
}

// VaultPage is one page of public Vault metadata. Pages of one tree share
// RootRevision and TreeRevision; a change on the tree uses Revision,
// TreeRevision, WriteEpoch and ApprovalRevision from the same read.
type VaultPage struct {
	Items            []control.VaultView
	Next             string `json:",omitempty"`
	RootRevision     uint64
	Revision         uint64
	ApprovalRevision uint64
	TreeRevision     uint64 `json:",omitempty"`
	WriteEpoch       uint64 `json:",omitempty"`
}

// VaultApprovalPlanQuery asks for one part of a realm's approval plan.
type VaultApprovalPlanQuery struct {
	Tenant string
	Plan   control.VaultApprovalPlanRequest
}

func (q VaultApprovalPlanQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) }

// NodeStorageQuery selects one page of registered storage roots, on one
// server when Node is set.
type NodeStorageQuery struct {
	Node  string `json:",omitempty"`
	After string `json:",omitempty"`
}

func (q NodeStorageQuery) Valid() bool {
	return (q.Node == "" || lifecycle.ValidID(q.Node)) && len(q.After) <= 512
}

// NodeStoragePage is one page of storage roots. Revision is the book's and
// RootRevision its root object's.
type NodeStoragePage struct {
	Items        []nodestorage.Root
	Next         string `json:",omitempty"`
	Revision     uint64
	RootRevision uint64
}

// NodeStorageSpaceQuery names one storage root to measure.
type NodeStorageSpaceQuery struct{ control.NodeStorageSelection }

func (q NodeStorageSpaceQuery) Valid() bool {
	return lifecycle.ValidID(q.Node) && lifecycle.ValidID(q.ID)
}

// NodeStorageSpaceReply is the owner's measured space of one root, checked
// against the committed index it was read at.
type NodeStorageSpaceReply struct {
	Space        nodestorage.Space
	Revision     uint64
	RootRevision uint64
	ModuleEpoch  uint64
	Index        uint64
}

// TenantStorageQuery selects one page of the storage roots a tenant may use.
type TenantStorageQuery struct {
	Tenant string
	Node   string `json:",omitempty"`
	After  string `json:",omitempty"`
}

func (q TenantStorageQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && (q.Node == "" || lifecycle.ValidID(q.Node)) && len(q.After) <= 512
}

// VaultMethod pages a realm's public Vault metadata. Read-only metadata
// stays available to current cleanup authority after retirement blocks
// new value and metadata writes.
var VaultMethod = Method[VaultQuery, VaultPage]{Name: "vault"}

// VaultApprovalPlanMethod returns one part of a realm's approval plan. A
// member that runs no workloads serves it only for an accepted original,
// so it can be found before its recovery call; fresh planning is not
// recovery.
var VaultApprovalPlanMethod = Method[VaultApprovalPlanQuery, control.VaultApprovalPart]{Name: "vault-approval-plan"}

// VaultWritePlanMethod returns the public plan of one Vault write; the
// ingress rule is the approval plan's, for an original write.
var VaultWritePlanMethod = Method[control.VaultWritePlanRequest, control.VaultWritePlan]{Name: "vault-write-plan"}

// NodeStorageMethod pages registered storage roots (administrators).
var NodeStorageMethod = Method[NodeStorageQuery, NodeStoragePage]{Name: "node-storage"}

// NodeStorageSpaceMethod asks the owner to measure one root and answers
// only when the root is unchanged at a newer leader read.
var NodeStorageSpaceMethod = Method[NodeStorageSpaceQuery, NodeStorageSpaceReply]{Name: "node-storage-space"}

// TenantStorageMethod pages the storage roots a tenant's volume or
// registry managers may place data on; the policy reader checks
// ManageVolumes or ManageRegistry on each server it shows.
var TenantStorageMethod = Method[TenantStorageQuery, control.TenantStoragePage]{Name: "tenant-storage"}
