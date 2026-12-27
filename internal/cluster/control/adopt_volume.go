// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// AdoptVolumeAction registers an app-managed volume an old cluster left on a
// node (next-version/adopt-command.md). It is the ordinary creation pipeline
// (Reserved, Creating, Ready) for the volume's scope, with the signed adopt
// operation as its original and with the owner node's signed check as the
// evidence that the engine volume under the old name is really there. The node
// then "creates" the volume by finding it under the adopted name, never by
// making or relabelling one.
const AdoptVolumeAction = "adopt-volume"

// VolumeAdopt is adopt-volume's payload: the item and the owner node's check.
// Stopped is the same node's proof that the old cluster is stopped on it,
// always required (two clusters must never write one disk). The state root
// it was asked about is the proof's own Subject: the importer says where the
// old cluster keeps it on that node, since an exported item cannot (the
// published exporters do not know it).
type VolumeAdopt struct {
	Adoption exportbundle.Adoption
	Check    adopt.Check
	Stopped  *adopt.Check `json:",omitempty"`
}

// VolumeAdoptionData is the Data of a "volumes" item: which scope the volume
// had, which node holds it under which engine name and old owner label, and
// the attributes the node's native spec needs.
type VolumeAdoptionData struct {
	Tenant, App, ID string
	Registry        string `json:",omitempty"`
	Images          string `json:",omitempty"`
	Node            string
	Native          string
	// Owner is the owner label the engine volume carries from the old cluster
	// (engine.Owner of the old cluster id and node key); labels cannot change.
	Owner          string
	UID, GID, Mode uint32
	Fixed          bool   `json:",omitempty"`
	FixedRoot      string `json:",omitempty"`
	FixedPath      string `json:",omitempty"`
	Retain         bool   `json:",omitempty"`
	CapacityBytes  uint64 `json:",omitempty"`
}

// VolumeAdopted is what a creation job and then the registered volume keep of
// the adoption: where it came from, the adopted engine name and owner label
// the node maps its native key to, and the check that confirmed it.
type VolumeAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	Native       string
	Owner        string
	// Node is the id, in this cluster, of the node adopted for the name the
	// bundle gives (the signed original keeps the name). The adoption stores
	// it once; every later check of the creation against its original reads
	// it from here.
	Node    string
	Check   adopt.Check
	Stopped *adopt.Check `json:",omitempty"`
}

// AdoptedNative is the engine volume a native key stands for: the exact
// engine name and the old owner label. A node maps the key to it.
type AdoptedNative struct{ Native, Owner string }

// volumeAdoptOf decodes the payload of an adopt-volume change into the item,
// its strict Data and the creation the ordinary pipeline takes for it.
func volumeAdoptOf(cluster [32]byte, change Change) (VolumeAdopt, VolumeAdoptionData, VolumeCreate, bool) {
	var w VolumeAdopt
	var d VolumeAdoptionData
	if canonical(change.Payload, &w) != nil || change.Expected != 0 || !strictAdoptData(w.Adoption.Data, &d) {
		return w, d, VolumeCreate{}, false
	}
	scope := volumes.Scope{Cluster: cluster, Tenant: d.Tenant, App: d.App, ID: d.ID, Registry: d.Registry, Images: d.Images, Generation: 1}
	if w.Adoption.OldID != scope.Key() || d.Fixed && (!scope.TenantManaged() || d.FixedRoot == "") {
		return w, d, VolumeCreate{}, false
	}
	return w, d, VolumeCreate{Scope: scope, Node: d.Node, UID: d.UID, GID: d.GID, Mode: d.Mode, QuotaMode: "observe", CapacityBytes: d.CapacityBytes}, true
}

// volumeCheckReason says why the owner node's check does not stand for the
// item, or "" when it does. The text is fixed: it never carries the node's own
// words, which can change between builds.
func volumeCheckReason(cluster, node [32]byte, a exportbundle.Adoption, d VolumeAdoptionData, ck adopt.Check, at int64) string {
	raw, err := hex.DecodeString(a.Digest)
	switch {
	case adopt.Verify(ck) != nil:
		return "the node's check does not verify"
	case ck.Kind != adopt.KindVolumeManaged:
		return "the check is not a managed volume check"
	case ck.Cluster != cluster:
		return "the check is for another cluster"
	case err != nil || len(raw) != len(ck.ExportDigest) || !slices.Equal(raw, ck.ExportDigest[:]):
		return "the check is for another export item"
	case ck.Node != node:
		return "the check is signed by another node than the owner"
	case ck.Subject != d.Native || ck.Expect != adopt.VolumeValue(d.Native, d.Owner):
		return "the check is for another engine volume"
	case ck.At > at+600 || ck.At < at-600:
		return "the check is not from the time of the adoption"
	case ck.Verdict != adopt.VerdictOK:
		word, _, _ := strings.Cut(ck.Reason, ":")
		if !slices.Contains([]string{adopt.ReasonAbsent, adopt.ReasonMismatch, adopt.ReasonRunning, adopt.ReasonUnreadable, adopt.ReasonUnsupported}, word) {
			word = "refused"
		}
		return "the node did not confirm the volume: " + word
	}
	return ""
}

// maxStopSockets bounds the sockets a stop proof names (the same bound the
// adopt-check question has).
const maxStopSockets = 8

// stoppedReason says why the node's proof that the old cluster is stopped does
// not stand for the item, or "" when it does. A node that is not the owner,
// another export, another cluster, another root, a stale proof and a verdict
// other than ok all refuse, in fixed words.
func stoppedReason(cluster, node [32]byte, a exportbundle.Adoption, ck *adopt.Check, at int64) string {
	if ck == nil {
		return "the adoption needs the node's proof that the old cluster is stopped"
	}
	raw, err := hex.DecodeString(a.Digest)
	switch {
	case !filepath.IsAbs(ck.Subject) || filepath.Clean(ck.Subject) != ck.Subject || len(ck.Subject) > 1024:
		return "the old state root is not usable"
	case adopt.Verify(*ck) != nil:
		return "the stop proof does not verify"
	case ck.Kind != adopt.KindOldClusterStop:
		return "the stop proof is not an old-cluster-stopped check"
	case ck.Cluster != cluster:
		return "the stop proof is for another cluster"
	case err != nil || len(raw) != len(ck.ExportDigest) || !slices.Equal(raw, ck.ExportDigest[:]):
		return "the stop proof is for another export item"
	case ck.Node != node:
		return "the stop proof is signed by another node than the owner"
	case len(ck.Sockets) > maxStopSockets:
		return "the stop proof names too many sockets"
	case ck.Expect != adopt.StoppedValue(ck.Subject, ck.Sockets...):
		return "the stop proof is for another state root or other sockets"
	case ck.At > at+600 || ck.At < at-600:
		return "the stop proof is not from the time of the adoption"
	case ck.Verdict != adopt.VerdictOK:
		word, _, _ := strings.Cut(ck.Reason, ":")
		if !slices.Contains([]string{adopt.ReasonAbsent, adopt.ReasonRunning, adopt.ReasonUnreadable, adopt.ReasonUnsupported}, word) {
			word = "refused"
		}
		return "the old cluster is not confirmed stopped: " + word
	}
	return ""
}

// reduceVolumeAdopt is the adopt-volume reduction: the checks, then a creation
// job like begin-volume-create makes, with the adoption on it.
func (p Policy) reduceVolumeAdopt(s state.State, c access.Catalog, v Volumes, op UserOperation) (map[string][]byte, state.Code) {
	w, d, q, ok := volumeAdoptOf(p.Cluster, op.Change)
	if !ok {
		return nil, state.Invalid
	}
	a := w.Adoption
	if refused, code := checkedAdoption(a, "volumes"); code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	if d.Images != "" {
		return refuse(AdoptCheckRefused, "adopt volumes: "+a.OldID+" is a server's cluster image store, which the node makes itself; it is not adopted")
	}
	adopted := func(x *VolumeAdopted) string {
		switch {
		case x == nil:
			return "other"
		case x.ExportDigest == a.Digest:
			return "same"
		}
		return "other"
	}
	status := "none"
	if e, exists := v.entries[volumeKey(q.Scope)]; exists {
		status = adopted(e.Adopted)
	} else if j, exists := v.creations[creationKey(q.Scope)]; exists {
		status = adopted(j.Adopted)
	}
	switch status {
	case "same":
		return refuse(AdoptAlready, "adopt volumes: "+a.OldID+" is already adopted from this export")
	case "other":
		return refuse(AdoptExists, "adopt volumes: a volume already exists at "+a.OldID)
	}
	if _, exists := c.Tenant(q.Scope.Tenant); !exists && !q.Scope.ClusterOwned() {
		return refuse(AdoptCheckRefused, "adopt volumes: the tenant "+q.Scope.Tenant+" of "+a.OldID+" is not adopted yet")
	}
	// The bundle names the node by its name; the volume is kept under the id of
	// the node adopted for it.
	node, named := p.adoptedNodeID(s, q.Node)
	if !named {
		return refuse(AdoptCheckRefused, "adopt volumes: the volume "+a.OldID+" names the node "+q.Node+", which was not re-registered")
	}
	name := q.Node
	q.Node = node
	if !q.Scope.ClusterOwned() {
		if err := c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Scope.Tenant, access.ManageVolumes, node); err != nil {
			return nil, state.Forbidden
		}
	}
	owner, err := p.workNodeOwner(s, node)
	if err != nil {
		return refuse(AdoptCheckRefused, "adopt volumes: the node "+name+" of "+a.OldID+" is not in the cluster")
	}
	if d.Fixed {
		return p.reduceFixedAdopt(s, c, v, op, w, d, q, owner)
	}
	if reason := volumeCheckReason(p.Cluster, owner, a, d, w.Check, op.At); reason != "" {
		return refuse(AdoptCheckRefused, "adopt volumes: "+a.OldID+": "+reason)
	}
	if reason := stoppedReason(p.Cluster, owner, a, w.Stopped, op.At); reason != "" {
		return refuse(AdoptCheckRefused, "adopt volumes: "+a.OldID+": "+reason)
	}
	if len(v.creations) >= 256 {
		return refuse(AdoptCheckRefused, "adopt volumes: too many volume creations are pending")
	}
	spec := createSpec(q, op, owner)
	if spec.Validate() != nil {
		return refuse(AdoptCheckRefused, "adopt volumes: "+a.OldID+" does not fit a native volume spec (owner, mode or ids)")
	}
	appClaim := q.Scope.App != "" && s.Object(deployment.ResourceKey("volume", q.Scope.Tenant, q.Scope.App, q.Scope.ID)).Present
	if !v.restoreTargetAvailable(q.Scope) || v.volumeReservations() >= maxVolumes || v.volumeMetadataSlots() >= maxVolumes || len(v.entries) >= maxVolumes || appClaim {
		return refuse(AdoptCheckRefused, "adopt volumes: the scope of "+a.OldID+" is not available, an app claims it, or the volumes are full")
	}
	if !v.admitOriginal(q.Scope.Tenant, q.Node, owner, q.CapacityBytes) {
		return nil, v.originalAdmissionRefusal(q.Scope.Tenant, q.Node, owner, q.CapacityBytes)
	}
	capacity, err := p.createCapacity(s, spec)
	if err != nil {
		if errors.Is(err, access.ErrDenied) {
			return nil, state.Forbidden
		}
		return nil, state.Invalid
	}
	v.creations[creationKey(q.Scope)] = VolumeCreation{Spec: spec, Origin: op, Revision: 1, Capacity: capacity, Phase: "Reserved",
		Adopted: &VolumeAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Native: d.Native, Owner: d.Owner, Node: q.Node, Check: w.Check, Stopped: w.Stopped}}
	return p.volumeCheckpoint(s, v)
}

// fixedCheckReason says why the node's check does not stand for the fixed
// directory of the item under root, or "" when it does.
func fixedCheckReason(cluster, node [32]byte, a exportbundle.Adoption, d VolumeAdoptionData, root nodestorage.Root, ck adopt.Check, at int64) string {
	raw, err := hex.DecodeString(a.Digest)
	switch {
	case adopt.Verify(ck) != nil:
		return "the node's check does not verify"
	case ck.Kind != adopt.KindVolumeFixed:
		return "the check is not a fixed directory check"
	case ck.Cluster != cluster:
		return "the check is for another cluster"
	case err != nil || len(raw) != len(ck.ExportDigest) || !slices.Equal(raw, ck.ExportDigest[:]):
		return "the check is for another export item"
	case ck.Node != node:
		return "the check is signed by another node than the owner"
	case ck.Subject != d.FixedPath || ck.Expect != adopt.FixedValue(d.FixedRoot, root.Attestation.Root.Path, d.FixedPath):
		return "the check is for another directory or storage root path"
	case ck.At > at+600 || ck.At < at-600:
		return "the check is not from the time of the adoption"
	case ck.Verdict != adopt.VerdictOK:
		word, _, _ := strings.Cut(ck.Reason, ":")
		if !slices.Contains([]string{adopt.ReasonAbsent, adopt.ReasonMismatch, adopt.ReasonUnreadable, adopt.ReasonUnsupported}, word) {
			word = "refused"
		}
		return "the node did not confirm the directory: " + word
	}
	return ""
}

// reduceFixedAdopt is adopt-volume for a tenant's own directory: the checks of
// register-fixed-volume against the adopted storage root, with the node's
// proof that the directory is there and that the old cluster is stopped. The
// node's creation never makes the directory.
func (p Policy) reduceFixedAdopt(s state.State, c access.Catalog, v Volumes, op UserOperation, w VolumeAdopt, d VolumeAdoptionData, q VolumeCreate, owner [32]byte) (map[string][]byte, state.Code) {
	a := w.Adoption
	refuse := func(reason string) (map[string][]byte, state.Code) {
		return state.RefuseCode(AdoptCheckRefused, "adopt volumes: "+a.OldID+": "+reason)
	}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return nil, state.Invalid
	}
	root, ok := roots.Root(q.Node, d.FixedRoot)
	if !ok {
		return refuse("the storage " + d.Node + "/" + d.FixedRoot + " is not adopted yet")
	}
	if root, err = roots.CanUse(c, op.Session.User, q.Scope.Tenant, q.Node, d.FixedRoot, root.Generation); err != nil {
		if errors.Is(err, access.ErrDenied) {
			return nil, state.Forbidden
		}
		return refuse("the storage " + d.Node + "/" + d.FixedRoot + " is not ready for the tenant (not attested by its node yet, draining, closed, or not allowed)")
	}
	if root.Definition.Key != owner {
		return refuse("the storage " + d.Node + "/" + d.FixedRoot + " belongs to another key than the node's")
	}
	if reason := fixedCheckReason(p.Cluster, owner, a, d, root, w.Check, op.At); reason != "" {
		return refuse(reason)
	}
	if reason := stoppedReason(p.Cluster, owner, a, w.Stopped, op.At); reason != "" {
		return refuse(reason)
	}
	selection := nodestorage.FixedSelection{Root: *root.Attestation, Path: d.FixedPath}.Clone()
	spec := fixedSpec(q.Scope, selection)
	if selection.Validate() != nil || spec.Validate() != nil {
		return refuse("the directory is not inside the storage root " + root.Attestation.Root.Path)
	}
	if len(v.creations) >= maxVolumes || !rootAdmits(root, v, root.Reference(p.Cluster), q.CapacityBytes) || !v.restoreTargetAvailable(q.Scope) || v.volumeReservations() >= maxVolumes || v.volumeMetadataSlots() >= maxVolumes || len(v.entries) >= maxVolumes {
		return refuse("the scope is not available, the storage has no room for it, or the volumes are full")
	}
	for _, other := range v.entries {
		if other.Native.Fixed != nil && !other.State.Deleted() && selection.Overlaps(other.Native.Fixed.Selection()) {
			return refuse("the directory overlaps a registered volume")
		}
	}
	for _, other := range v.creations {
		if other.Fixed != nil && creationPending(other.Phase) && selection.Overlaps(*other.Fixed) {
			return refuse("the directory overlaps a volume being created")
		}
	}
	if !v.admitOriginal(q.Scope.Tenant, q.Node, owner, q.CapacityBytes) {
		return nil, v.originalAdmissionRefusal(q.Scope.Tenant, q.Node, owner, q.CapacityBytes)
	}
	capacity, err := p.createCapacity(s, spec)
	if err != nil {
		return nil, state.Forbidden
	}
	v.creations[creationKey(q.Scope)] = VolumeCreation{Spec: spec, Origin: op, Revision: 1, Capacity: capacity, Phase: "Reserved", Fixed: &selection,
		Adopted: &VolumeAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Native: d.Native, Owner: d.Owner, Node: q.Node, Check: w.Check, Stopped: w.Stopped}}
	return p.volumeCheckpoint(s, v)
}

// creationOrigin says whether a creation job's original is a begin-volume-create
// or an adopt-volume that matches the job's adoption, and gives the creation it
// asked for.
func (p Policy) creationOrigin(j VolumeCreation, q *VolumeCreate) bool {
	if j.Origin.Change.Action == AdoptVolumeAction {
		_, d, create, ok := volumeAdoptOf(p.Cluster, j.Origin.Change)
		if !ok || j.Adopted == nil || j.Adopted.Native != d.Native || j.Adopted.Owner != d.Owner || j.Adopted.Check.Subject != d.Native || j.Adopted.Node == "" {
			return false
		}
		// The original names the node; the creation is for the node adopted
		// for it.
		create.Node = j.Adopted.Node
		*q = create
		return true
	}
	return j.Adopted == nil && j.Origin.Change.Action == "begin-volume-create" && j.Origin.Change.Expected == 0 && canonical(j.Origin.Change.Payload, q) == nil
}

// AdoptedNatives lists the engine volumes adopted volumes stand for, by native
// key: what a node maps a key to instead of deriving the name a new cluster
// would give. A volume still being created counts, because the node's
// creation is what finds it.
func (p Policy) AdoptedNatives(s state.State) (map[string]AdoptedNative, error) {
	v, err := p.Volumes(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedNative{}
	for _, j := range v.creations {
		if j.Adopted != nil && j.Fixed == nil {
			out[volumes.NativeKey(j.Spec)] = AdoptedNative{Native: j.Adopted.Native, Owner: j.Adopted.Owner}
		}
	}
	for _, e := range v.entries {
		if e.Adopted != nil && e.Native.Fixed == nil {
			out[volumes.NativeKey(e.Native.Spec)] = AdoptedNative{Native: e.Adopted.Native, Owner: e.Adopted.Owner}
		}
	}
	return out, nil
}

// AdoptedVolumes lists the volumes registered from an export, by old ID. A
// volume counts once it is registered (the node has found it), not while the
// creation is pending.
func (p Policy) AdoptedVolumes(s state.State) (map[string]AdoptedItem, error) {
	v, err := p.Volumes(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, e := range v.entries {
		if e.Adopted != nil {
			out[e.Adopted.OldID] = AdoptedItem{Digest: e.Adopted.ExportDigest, NewID: e.State.Scope().Key()}
		}
	}
	return out, nil
}
