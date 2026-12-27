// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/registry"
)

type ImageBuildRegistryRequest struct {
	Tenant, Job   string
	Snapshot      [32]byte
	Action, Image string
	At            int64
	// Folder replaces the job for a folder build.
	Folder *buildpermit.Signed `json:",omitempty"`
}
type ImageBuildRegistryPermit struct {
	Subject      registry.BuildSubject
	Run          RegistryRunRef
	Repository   string
	Index, Epoch uint64
	Folder       *buildpermit.Signed `json:",omitempty"`
}

// A native builder uses its retained job grant, not a refreshed user session
// and not an invented app Task. Pull preflight is bounded by current tenant
// trust; the actual executable FROM pins are fixed by the signed begin report.
func (p Policy) ImageBuildRegistryPermit(s state.State, caller [32]byte, q ImageBuildRegistryRequest) (ImageBuildRegistryPermit, error) {
	p, err := p.Current(s)
	if err != nil {
		return ImageBuildRegistryPermit{}, err
	}
	if !validID(q.Tenant) || !validID(q.Job) || q.Snapshot == ([32]byte{}) || q.At <= 0 || q.Action != "pull" && q.Action != "push" || q.Action == "push" && q.Image != "" || q.Action == "pull" && q.Image == "" {
		return ImageBuildRegistryPermit{}, access.ErrInvalid
	}
	if q.Folder != nil {
		return p.folderRegistryPermit(s, caller, q)
	}
	work, err := p.ImageBuildJobWork(s, caller, ImageBuildJobWorkQuery{Tenant: q.Tenant, ID: q.Job, At: q.At})
	if err != nil || !work.Allowed || work.Run.Spec.Digest() != q.Snapshot || q.Action == "push" && work.Run.Phase != "running" && work.Run.Phase != "unknown" {
		return ImageBuildRegistryPermit{}, access.ErrDenied
	}
	spec := work.Run.Spec
	authority := spec.RegistryAuthority
	repository := spec.Context.Repository
	if q.Action == "pull" {
		image, err := access.PinImage(q.Image)
		if err != nil || image.Reference != q.Image {
			return ImageBuildRegistryPermit{}, access.ErrInvalid
		}
		c, err := p.Catalog(s)
		if err != nil {
			return ImageBuildRegistryPermit{}, err
		}
		if _, err := c.CheckImageTrust(q.Tenant, q.Image); err != nil || p.imageCacheAvailable(s, spec.Scope.Root.Node, q.Image) != nil {
			return ImageBuildRegistryPermit{}, access.ErrDenied
		}
		authority = image.Registry
		repository = image.Repository
		if work.Run.Phase != "queued" && !slices.ContainsFunc(work.Run.Frozen(), func(input imagebuild.FrozenSource) bool { return input.Image == q.Image }) {
			return ImageBuildRegistryPermit{}, access.ErrDenied
		}
	}
	book, err := p.Registries(s)
	if err != nil {
		return ImageBuildRegistryPermit{}, err
	}
	var selected *RegistryEntry
	for _, entry := range book.Entries() {
		if !registryHoldsAuthority(entry, authority) {
			continue
		}
		if selected != nil || entry.Spec.Tenant != q.Tenant {
			return ImageBuildRegistryPermit{}, access.ErrDenied
		}
		copy := entry
		selected = &copy
	}
	if selected == nil || selected.Deleted || !selected.Spec.Enabled || selected.Active == nil || selected.Active.Draining || selected.Active.Ready == nil || selected.Active.Spec != selected.Spec {
		return ImageBuildRegistryPermit{}, access.ErrConflict
	}
	entry := *selected
	if q.Action == "pull" && work.Run.Phase != "queued" {
		builds, err := p.ImageBuilds(s)
		if err != nil {
			return ImageBuildRegistryPermit{}, err
		}
		row, _ := builds.Job(q.Tenant, q.Job)
		if !slices.ContainsFunc(row.Sources, func(source ImageBuildSourceBinding) bool {
			return source.Image == q.Image && source.Managed != nil && source.Managed.ID == entry.Spec.ID && source.Managed.Generation == entry.Active.Generation && source.Managed.Definition == entry.Spec.Digest() && source.Owner == entry.Active.Owner
		}) {
			return ImageBuildRegistryPermit{}, access.ErrDenied
		}
	}
	if q.Action == "push" && (entry.Spec.ID != spec.Policy.Registry || entry.Generation != spec.RegistryGeneration || entry.Spec.Digest() != spec.RegistrySpec) {
		return ImageBuildRegistryPermit{}, access.ErrDenied
	}
	current, err := p.RegistryWork(s, entry.Active.Owner, RegistryWorkRequest{RegistrySelection: RegistrySelection{Tenant: q.Tenant, ID: entry.Spec.ID}, At: q.At})
	if err != nil || !current.MayStart || current.Entry.Active == nil || current.Entry.Active.Generation != entry.Active.Generation {
		return ImageBuildRegistryPermit{}, access.ErrDenied
	}
	return ImageBuildRegistryPermit{Subject: registry.BuildSubject{Tenant: q.Tenant, Job: q.Job, Snapshot: q.Snapshot, Node: caller, Image: q.Image}, Run: entry.Active.Reference(), Repository: repository, Index: s.Index(), Epoch: s.ModuleEpoch()}, nil
}

// folderRegistryPermit is ImageBuildRegistryPermit for a folder build: a push
// to the policy's registry under the permit's repository, or the pull of a
// digest of an image the permit names.
func (p Policy) folderRegistryPermit(s state.State, caller [32]byte, q ImageBuildRegistryRequest) (ImageBuildRegistryPermit, error) {
	refuse := func(why string) (ImageBuildRegistryPermit, error) {
		return ImageBuildRegistryPermit{}, fmt.Errorf("%w: %s", ErrBuildPermit, why)
	}
	permit := q.Folder.Permit
	if permit.Tenant != q.Tenant || permit.ID != q.Job {
		return refuse("it is for another build")
	}
	place, err := p.FolderPermit(s, caller, q.At, *q.Folder)
	if err != nil {
		return ImageBuildRegistryPermit{}, err
	}
	authority, repository := "", permit.Repository
	if q.Action == "pull" {
		image, err := access.PinImage(q.Image)
		if err != nil || image.Reference != q.Image {
			return ImageBuildRegistryPermit{}, access.ErrInvalid
		}
		named := func(reference string) bool {
			n, err := access.ParseImage(reference)
			return err == nil && n.Registry == image.Registry && n.Repository == image.Repository
		}
		if !named(place.Policy.BuilderImage) && !slices.ContainsFunc(permit.Images, named) {
			return refuse("it does not name the image " + q.Image)
		}
		c, err := p.Catalog(s)
		if err != nil {
			return ImageBuildRegistryPermit{}, err
		}
		if _, err := c.CheckImageTrust(q.Tenant, q.Image); err != nil || p.imageCacheAvailable(s, place.Root.Node, q.Image) != nil {
			return refuse("the image is not trusted or is held: " + q.Image)
		}
		authority, repository = image.Registry, image.Repository
	}
	book, err := p.Registries(s)
	if err != nil {
		return ImageBuildRegistryPermit{}, err
	}
	var selected []RegistryEntry
	for _, entry := range book.Entries() {
		if q.Action == "push" && entry.Spec.Tenant == q.Tenant && entry.Spec.ID == place.Policy.Registry || q.Action == "pull" && registryHoldsAuthority(entry, authority) {
			selected = append(selected, entry)
		}
	}
	if len(selected) != 1 || selected[0].Spec.Tenant != q.Tenant {
		return refuse("no registry of the tenant holds it")
	}
	entry := selected[0]
	if entry.Deleted || !entry.Spec.Enabled || entry.Active == nil || entry.Active.Draining || entry.Active.Ready == nil || entry.Active.Spec != entry.Spec {
		return ImageBuildRegistryPermit{}, access.ErrConflict
	}
	return ImageBuildRegistryPermit{Subject: registry.BuildSubject{Tenant: q.Tenant, Job: q.Job, Snapshot: q.Snapshot, Node: caller, Image: q.Image}, Run: entry.Active.Reference(), Repository: repository, Index: s.Index(), Epoch: s.ModuleEpoch(), Folder: q.Folder}, nil
}
