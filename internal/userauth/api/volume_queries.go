// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// VolumePageQuery selects one page of a tenant's volumes, backups or
// restores. An empty Tenant asks for the whole cluster (administrators).
type VolumePageQuery struct {
	Tenant string `json:",omitempty"`
	After  string `json:",omitempty"`
}

func (q VolumePageQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && len(q.After) <= 512
}

// VolumeRows is one page of the volumes book. Revision is the book's
// revision and RootRevision its root object's; pages of one list must share
// RootRevision. ModuleEpoch is the epoch a change built from the page uses.
type VolumeRows[T any] struct {
	Items        []T
	Next         string `json:",omitempty"`
	Revision     uint64
	RootRevision uint64
	ModuleEpoch  uint64
}

// VolumeArchivesPage is one page of Volume archives with the public
// recipient keys new packages are sealed to. Keys.Revision is what
// set-volume-archive-admin-key expects.
type VolumeArchivesPage struct {
	VolumeRows[control.VolumeArchiveView]
	Keys control.VolumeArchiveKeys
}

// VolumeQuery names one volume of a tenant.
type VolumeQuery struct {
	Tenant string
	Volume control.VolumeSelector
}

// Valid takes a tenant volume too; a method that serves only app volumes
// refuses it in its own policy read.
func (q VolumeQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && q.Volume.Named() }

// VolumeUsageReply is the owner's measured usage of one volume, checked
// against the committed index it was read at.
type VolumeUsageReply struct {
	Usage        volumes.Usage
	Index        uint64
	RootRevision uint64
}

// VolumeBackupSourceReply is the owner's backup preflight for one volume;
// begin-volume-backup expects VolumeRevision and ModuleEpoch.
type VolumeBackupSourceReply struct {
	Source         control.VolumeBackupSource
	VolumeRevision uint64
	ModuleEpoch    uint64
	RootRevision   uint64
	Index          uint64
}

// VolumeFilePlanQuery asks for the plan of one volume file change.
type VolumeFilePlanQuery struct {
	Tenant string
	File   control.VolumeFileQuery
}

func (q VolumeFilePlanQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && q.File.Valid(false) }

// VolumeFileStatusQuery names one accepted volume file change.
type VolumeFileStatusQuery struct {
	Tenant string
	ID     string
}

func (q VolumeFileStatusQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && control.VolumeFileQuery{ID: q.ID}.Valid(true)
}

type (
	VolumesPage        = VolumeRows[control.VolumeView]
	VolumeBackupsPage  = VolumeRows[control.VolumeBackupView]
	VolumeRestoresPage = VolumeRows[control.VolumeRestoreView]
)

// VolumesMethod pages volumes with each owner's last periodic usage scan;
// usage is an observation outside Raft and stays unknown when the
// reports cannot be read.
var VolumesMethod = Method[VolumePageQuery, VolumesPage]{Name: "volumes"}

var VolumeBackupsMethod = Method[VolumePageQuery, VolumeBackupsPage]{Name: "volume-backups"}

var VolumeRestoresMethod = Method[VolumePageQuery, VolumeRestoresPage]{Name: "volume-restores"}

var VolumeArchivesMethod = Method[VolumePageQuery, VolumeArchivesPage]{Name: "volume-archives"}

// VolumeUsageMethod asks the owner to measure one volume and answers only
// when the volume is unchanged at a newer leader read.
var VolumeUsageMethod = Method[VolumeQuery, VolumeUsageReply]{Name: "volume-usage"}

// Mount states of one server in a VolumeMountsReply.
const (
	// VolumeMounted: every consumer there has its mount.
	VolumeMounted = "attached"
	// VolumeNotMounted: a consumer there has no mount now.
	VolumeNotMounted = "detached"
	// VolumeMountNoAnswer: the server could not be reached.
	VolumeMountNoAnswer = "no-answer"
	// VolumeMountUnknown: the server answered without telling.
	VolumeMountUnknown = "unknown"
)

// VolumeMount is one server that uses a shared Volume from away.
type VolumeMount struct {
	Node string
	// Consumers is how many tasks on Node use the Volume; Writable says
	// whether one of them writes.
	Consumers int
	Writable  bool
	State     string
	// Error says why the server's last attach failed, when it is not
	// mounted; the raw error stays in that server's log.
	Error string `json:",omitempty"`
}

// VolumeMountsReply lists the servers that use one Volume from away, by name.
type VolumeMountsReply struct {
	Scope volumes.Scope
	Nodes []VolumeMount
	Index uint64
}

// VolumeMountsMethod asks every server that uses one Volume from away whether
// it has it mounted.
var VolumeMountsMethod = Method[VolumeQuery, VolumeMountsReply]{Name: "volume-mounts"}

// VolumeBackupSourceMethod asks the owner for a backup preflight and
// answers only when the volume's revision is unchanged at a newer read.
var VolumeBackupSourceMethod = Method[VolumeQuery, VolumeBackupSourceReply]{Name: "volume-backup-source"}

// The volume file plan and status check exact manager or folder-grant +
// Read authority, credential ceilings and the selected volume and path
// against the committed view before they expose a result.
var VolumeFilePlanMethod = Method[VolumeFilePlanQuery, control.VolumeFilePlan]{Name: "volume-file-plan"}

var VolumeFileStatusMethod = Method[VolumeFileStatusQuery, control.VolumeFileView]{Name: "volume-file-status"}
