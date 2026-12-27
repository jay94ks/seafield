// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/secrets"
)

// RegistryImagePermit is a current, owner-only read. Managed and external
// definitions are exclusive. With neither, trusted external access is anonymous.
type RegistryImageRequest struct {
	AppBindingRequest
	Image    string
	ConfigID string `json:",omitempty"` // optional resolved native cache fence, never an origin proof
}
type RegistryImagePermit struct {
	Subject        registry.TaskSubject
	Registry       *registry.Specification `json:",omitempty"`
	External       *images.Source          `json:",omitempty"`
	ExternalInputs *RegistryImageInputs    `json:",omitempty"`
	Index, Epoch   uint64
}

type RegistryImageInput struct {
	Realm    string
	Leaf     secrets.Leaf
	Provider secrets.WriteProfile
}
type RegistryImageInputs struct {
	ReadSet [32]byte
	Entries []RegistryImageInput
}

func (p Policy) RegistryImagePermit(s state.State, caller [32]byte, q RegistryImageRequest) (RegistryImagePermit, error) {
	if q.At <= 0 {
		return RegistryImagePermit{}, access.ErrDenied
	}
	permit, err := p.AppBindingPermit(s, caller, q.AppBindingRequest)
	if err != nil {
		// Prepare before stopping (Z3): a stop-first replacement retires
		// the original first, which closes its binding to new work. Only a
		// pull of the image this deploy plans for the same Task stays open.
		permit, err = p.retiringPrefetchPermit(s, caller, q)
		if err != nil {
			return RegistryImagePermit{}, err
		}
	}
	binding, err := deployment.DecodeBinding(permit.Binding)
	if err != nil {
		return RegistryImagePermit{}, access.ErrDenied
	}
	needs := binding.Needs()
	if q.ConfigID != "" && (!images.ValidCacheID(q.ConfigID) || p.imageCacheAvailable(s, needs.Use.Node, q.ConfigID) != nil) {
		return RegistryImagePermit{}, access.ErrDenied
	}
	var goal deployment.GoalCommand
	object := s.Object(q.Task.Key)
	if canonical([]byte(object.Value), &goal) != nil || goal.Kind != "task" || goal.Owner != caller || goal.Tenant != needs.Use.Tenant {
		return RegistryImagePermit{}, access.ErrDenied
	}
	var service deployment.ComposeService
	if json.Unmarshal(goal.Config, &service) != nil {
		return RegistryImagePermit{}, access.ErrDenied
	}
	original, imageErr := access.PinImage(service.Image)
	requested, requestErr := access.PinImage(q.Image)
	if imageErr != nil && requestErr == nil {
		// A tag: the deploy's resolution (or the server's own copy when the
		// deploy could not resolve it) names the digest, or the Task's
		// container was made from an earlier image of that repository and a
		// redeploy kept it (lab tagt: its restart was denied after v1 moved).
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return RegistryImagePermit{}, err
		}
		if e, ok := apps.Execution(goal.Tenant, goal.App); ok && e.TaskImageAllowed(service.Image, requested.Reference) {
			original, imageErr = requested, nil
		}
	}
	if requestErr == nil && (imageErr != nil || original != requested) {
		// Prepare before stopping (devel/design/zero-downtime-apply.md Z3):
		// while this Task's original still runs, its node may pull the image
		// the active deploy plans for the same Task, under the original's
		// binding, so a stop-first replacement does not stop it first.
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return RegistryImagePermit{}, err
		}
		if plannedTaskImage(apps, goal, q.Task.Key, caller, requested.Reference) {
			original, imageErr = requested, nil
		}
	}
	if imageErr != nil || requestErr != nil || original != requested {
		return RegistryImagePermit{}, access.ErrDenied
	}
	catalog, err := p.Catalog(s)
	if err != nil {
		return RegistryImagePermit{}, err
	}
	image, err := catalog.CheckImage(needs.Use.User, needs.Use.Tenant, needs.Use.Node, q.Image)
	if err != nil {
		return RegistryImagePermit{}, err
	}
	out := RegistryImagePermit{Subject: registry.TaskSubject{Task: q.Task, Binding: q.Digest, Node: caller, Image: image.Reference}, Index: s.Index(), Epoch: s.ModuleEpoch()}
	book, err := p.Registries(s)
	if err != nil {
		return RegistryImagePermit{}, err
	}

	var selected *RegistryEntry
	retained := false
	for _, entry := range book.Entries() {
		activeMatch := entry.Active != nil && entry.Active.Spec.Authority == image.Registry
		if entry.Spec.Authority != image.Registry && !activeMatch {
			continue
		}
		retained = true
		if entry.Deleted && entry.Active == nil {
			continue
		}
		// A definition can be replaced while its old run is still joining. Both
		// authorities remain managed until the original run is really closed.
		if selected != nil {
			return RegistryImagePermit{}, access.ErrDenied
		}
		copy := entry
		selected = &copy
	}
	if selected == nil {
		if retained {
			return RegistryImagePermit{}, access.ErrDenied
		}
		external, err := p.ExternalRegistryForImage(s, needs.Use.Tenant, image)
		if err != nil {
			return RegistryImagePermit{}, err
		}
		out.External = external
		if external != nil && len(external.References()) > 0 {
			var expected []deployment.Source
			for _, ref := range external.References() {
				expected = append(expected, deployment.Source{Realm: ref.Realm, Object: ref.ID})
			}
			if !slices.Equal(needs.RegistrySources, expected) {
				return RegistryImagePermit{}, access.ErrDenied
			}
			vault, err := p.Vault(s)
			if err != nil {
				return RegistryImagePermit{}, err
			}
			reads, err := p.bindingGrantReads(s, vault, catalog, binding.RegistryGrants(), q.At)
			if err != nil {
				return RegistryImagePermit{}, err
			}
			fingerprint, err := json.Marshal(struct {
				Subject registry.TaskSubject
				Source  images.Source
				Reads   []AppInputRead
			}{out.Subject, *external, reads})
			if err != nil {
				return RegistryImagePermit{}, err
			}
			inputs := RegistryImageInputs{ReadSet: sha256.Sum256(fingerprint)}
			inputs.Entries, err = registrySourceReadInputs(*external, reads)
			if err != nil {
				return RegistryImagePermit{}, err
			}
			out.ExternalInputs = &inputs
		}
		return out, nil
	}
	entry := *selected
	off, err := p.clusterRegistryOff(s, needs.Use.Tenant, entry.Spec)
	if err != nil {
		return RegistryImagePermit{}, err
	}
	if entry.Spec.Authority != image.Registry || entry.Spec.Tenant != needs.Use.Tenant && entry.Spec.Tenant != "" || off || entry.Deleted || !entry.Spec.Enabled || entry.Active == nil || entry.Active.Draining || entry.Active.Ready == nil || entry.Active.Spec != entry.Spec || entry.Active.SpecRevision != entry.Revision {
		return RegistryImagePermit{}, access.ErrDenied
	}
	work, err := p.RegistryWork(s, entry.Active.Owner, RegistryWorkRequest{RegistrySelection: RegistrySelection{Tenant: entry.Spec.Tenant, ID: entry.Spec.ID}, At: q.At})
	if err != nil || !work.MayStart {
		return RegistryImagePermit{}, access.ErrDenied
	}
	spec := entry.Spec
	out.Registry = &spec

	return out, nil
}

// Shared exact leaf/key selection for Task authentication and source service
// authentication. Neither caller may turn a group into arbitrary value reads.
func registrySourceReadInputs(spec images.Source, reads []AppInputRead) ([]RegistryImageInput, error) {
	var entries []RegistryImageInput
	for _, ref := range spec.References() {
		found := false
		for _, read := range reads {
			if read.Realm != ref.Realm {
				continue
			}
			for _, leaf := range read.Plan.Leaves {
				if leaf.Secret != ref.ID {
					continue
				}
				if c := spec.Credential; c != nil && c.Realm == ref.Realm && c.ID == ref.ID && (!slices.Contains(leaf.Reference.Keys, c.UsernameKey) || !slices.Contains(leaf.Reference.Keys, c.PasswordKey)) {
					return nil, access.ErrDenied
				}
				if c := spec.CA; c != nil && c.Realm == ref.Realm && c.ID == ref.ID && !slices.Contains(leaf.Reference.Keys, c.Key) {
					return nil, access.ErrDenied
				}
				for _, profile := range read.Profiles {
					if !found && profile.ID == leaf.Reference.Profile && profile.Enabled && profile.Values {
						entries = append(entries, RegistryImageInput{ref.Realm, leaf, profile})
						found = true
					}
				}
			}
		}
		if !found {
			return nil, access.ErrDenied
		}
	}
	return entries, nil
}

// PrefetchCredentials reports whether a pull of image can be authorised with
// a Task binding that names sources: an image of a cluster registry or of a
// source without credentials always can, one of an external registry with
// credentials only when the binding holds exactly those.
func (p Policy) PrefetchCredentials(s state.State, tenant, image string, sources []deployment.Source) (bool, error) {
	pinned, err := access.PinImage(image)
	if err != nil {
		return false, err
	}
	book, err := p.Registries(s)
	if err != nil {
		return false, err
	}
	for _, entry := range book.Entries() {
		if entry.Spec.Authority == pinned.Registry || entry.Active != nil && entry.Active.Spec.Authority == pinned.Registry {
			return true, nil
		}
	}
	external, err := p.ExternalRegistryForImage(s, tenant, pinned)
	if err != nil || external == nil {
		return err == nil, err
	}
	for i, ref := range external.References() {
		if i >= len(sources) || sources[i] != (deployment.Source{Realm: ref.Realm, Object: ref.ID}) {
			return false, nil
		}
	}
	return true, nil
}

// plannedTaskImage reports whether the active deploy of goal's app plans
// image for the Task key on caller's node.
func plannedTaskImage(apps Apps, goal deployment.GoalCommand, key string, caller [32]byte, image string) bool {
	e, ok := apps.Execution(goal.Tenant, goal.App)
	if !ok {
		return false
	}
	for _, step := range e.Steps() {
		if step.Kind != "task" || step.Key != key || step.Owner != caller {
			continue
		}
		var service deployment.ComposeService
		if json.Unmarshal(step.Goal, &service) != nil {
			return false
		}
		if pinned, err := access.PinImage(service.Image); err == nil {
			return pinned.Reference == image
		}
		return e.TaskImageAllowed(service.Image, image)
	}
	return false
}

// retiringPrefetchPermit is the binding permit of a Task whose original is
// being retired by its app's active replacement, for pulling exactly the image
// that deploy plans for it on caller's node.
func (p Policy) retiringPrefetchPermit(s state.State, caller [32]byte, q RegistryImageRequest) (AppBindingPermit, error) {
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(caller) {
		return AppBindingPermit{}, access.ErrDenied
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return AppBindingPermit{}, err
	}
	var goal deployment.GoalCommand
	var service deployment.ComposeService
	if canonical([]byte(s.Object(q.Task.Key).Value), &goal) != nil || goal.Kind != "task" || goal.Owner != caller || json.Unmarshal(goal.Config, &service) != nil {
		return AppBindingPermit{}, access.ErrDenied
	}
	requested, err := access.PinImage(q.Image)
	if current, currentErr := access.PinImage(service.Image); err != nil || currentErr == nil && current == requested || !plannedTaskImage(apps, goal, q.Task.Key, caller, requested.Reference) {
		return AppBindingPermit{}, access.ErrDenied
	}
	entry := apps.entries[appKey(goal.Tenant, goal.App)]
	e, active := entry.Inventory.Execution()
	if _, replacing := e.Replacement(); !active || !replacing || e.Status() != "Applying" && e.Status() != "Planned" {
		return AppBindingPermit{}, access.ErrDenied
	}
	return p.appBindingPermitFromApps(s, caller, q.AppBindingRequest, apps, true)
}
