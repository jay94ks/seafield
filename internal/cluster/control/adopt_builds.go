// SPDX-License-Identifier: Apache-2.0

package control

import (
	"math"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// Adoption of the build settings of an older cluster: the build policy of a
// tenant and its build context definitions. The export names servers and
// storage roots by name; the payload carries the item and, beside it, the same
// definition with this cluster's server IDs and root references, so that the
// recorded origin of a policy or context holds the definition exactly as a set
// command does. The reducer accepts it only when it says what the item says.
const (
	AdoptImageBuildPolicyAction  = "adopt-image-build-policies"
	AdoptImageBuildContextAction = "adopt-image-build-contexts"
)

// BuildRootName names a storage root by the server's name in the old cluster.
type BuildRootName struct{ Node, Root string }

// BuildPolicyAdoption is the Data of an "image-build-policies" item.
type BuildPolicyAdoption struct {
	Tenant         string
	Nodes          []BuildRootName
	Concurrency    uint32
	Seconds        uint64
	CPUMillis      uint64
	MemoryBytes    int64
	WorkspaceBytes int64
	CacheBytes     int64
	Registry       string
	Platforms      []string
	BuilderImage   string
	Cleanup        imagebuild.CleanupPolicy
}

// BuildContextAdoption is the Data of an "image-build-contexts" item. Secrets
// are named; a git context names a credential profile of the server's own
// configuration.
type BuildContextAdoption struct {
	Tenant, ID, Kind string
	Root             BuildRootName
	Dockerfile       string
	Arguments        map[string]string        `json:",omitempty"`
	Secrets          []imagebuild.SecretMount `json:",omitempty"`
	Repository       string
	Tags             []string
	Platforms        []string
	Git              *imagebuild.GitContext `json:",omitempty"`
}

// ImageBuildPolicyAdopt is the payload of adopt-image-build-policies. Spec is
// absent when the adoption is taken back.
type ImageBuildPolicyAdopt struct {
	Item exportbundle.Adoption
	Spec *imagebuild.Policy `json:",omitempty"`
}

// ImageBuildContextAdopt is the payload of adopt-image-build-contexts.
type ImageBuildContextAdopt struct {
	Item exportbundle.Adoption
	Spec *imagebuild.ContextSpec `json:",omitempty"`
}

// buildOrigin is what a command that defines or removes a build policy or a
// context says, whether it is a set command or an adoption.
type buildOrigin struct {
	adopted, deleted bool
	policy           imagebuild.Policy
	context          imagebuild.ContextSpec
}

func policyOrigin(change Change) (buildOrigin, bool) {
	switch change.Action {
	case "set-image-build-policy":
		var q ImageBuildPolicyPut
		if canonical(change.Payload, &q) != nil {
			return buildOrigin{}, false
		}
		return buildOrigin{policy: q.Spec}, true
	case "delete-image-build-policy":
		return buildOrigin{deleted: true}, true
	case AdoptImageBuildPolicyAction:
		var q ImageBuildPolicyAdopt
		if canonical(change.Payload, &q) != nil {
			return buildOrigin{}, false
		}
		if q.Spec == nil {
			return buildOrigin{adopted: true, deleted: true}, true
		}
		return buildOrigin{adopted: true, policy: *q.Spec}, true
	}
	return buildOrigin{}, false
}

func contextOrigin(change Change) (buildOrigin, bool) {
	switch change.Action {
	case "put-build-context":
		var q ImageBuildContextPut
		if canonical(change.Payload, &q) != nil {
			return buildOrigin{}, false
		}
		return buildOrigin{context: q.Spec}, true
	case "delete-build-context":
		return buildOrigin{deleted: true}, true
	case AdoptImageBuildContextAction:
		var q ImageBuildContextAdopt
		if canonical(change.Payload, &q) != nil {
			return buildOrigin{}, false
		}
		if q.Spec == nil {
			return buildOrigin{adopted: true, deleted: true}, true
		}
		return buildOrigin{adopted: true, context: *q.Spec}, true
	}
	return buildOrigin{}, false
}

// follows says that the origin's command produced revision: a set command
// names the revision before it, an adoption none.
func (o buildOrigin) follows(change Change, revision uint64) bool {
	return o.adopted && change.Expected == 0 || !o.adopted && revision > 0 && change.Expected == revision-1
}

func buildPolicyContent(x imagebuild.Policy) imagebuild.Policy {
	x.Nodes = slices.Clone(x.Nodes)
	slices.SortFunc(x.Nodes, func(a, b imagebuild.NodeRoot) int { return strings.Compare(a.Node, b.Node) })
	return x
}

// adoptBuildPolicy applies one "image-build-policies" item to the tenant's
// record r.
func (p Policy) adoptBuildPolicy(s state.State, c access.Catalog, b ImageBuildCatalog, op UserOperation) (ImageBuildPolicyRecord, bool, map[string][]byte, state.Code) {
	var none ImageBuildPolicyRecord
	fail := func(w map[string][]byte, code state.Code) (ImageBuildPolicyRecord, bool, map[string][]byte, state.Code) {
		return none, false, w, code
	}
	refuse := func(reason string) (ImageBuildPolicyRecord, bool, map[string][]byte, state.Code) {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt image-build-policies: "+reason))
	}
	var q ImageBuildPolicyAdopt
	if canonical(op.Change.Payload, &q) != nil || op.Change.Expected != 0 {
		return fail(nil, state.Invalid)
	}
	a := q.Item
	if w, code := checkedAdoption(a, "image-build-policies"); code != state.Applied {
		return fail(w, code)
	}
	tenant := a.OldID
	r, found := b.Policy(tenant)
	var rec *adoptedSetting
	if found && r.Adopted != nil {
		rec = r.Adopted.record(r.Deleted || writtenDigest(buildPolicyContent(r.Spec)) != r.Adopted.Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the build policy of "+tenant)
	switch {
	case verdict == settingRefused:
		return fail(w, code)
	case verdict == settingNew && found && !r.Deleted:
		return fail(refuseAdopt(AdoptExists, "adopt image-build-policies: the tenant "+tenant+" already has a build policy"))
	case r.Revision == math.MaxUint64:
		return fail(nil, state.Invalid)
	}
	if len(a.Data) == 0 {
		if q.Spec != nil {
			return fail(nil, state.Invalid)
		}
		for _, ctx := range b.Contexts {
			if ctx.Spec.Tenant == tenant && !ctx.Deleted {
				return refuse("a build context of the tenant " + tenant + " remains")
			}
		}
		r.Deleted, r.Adopted = true, nil
	} else {
		var d BuildPolicyAdoption
		if !strictAdoptData(a.Data, &d) || d.Tenant != tenant || q.Spec == nil {
			return fail(refuseAdopt(AdoptDigestMismatch, "adopt image-build-policies: the item's data is not the policy of "+tenant))
		}
		if _, ok := c.Tenant(tenant); !ok {
			return refuse("the tenant " + tenant + " is not adopted yet")
		}
		spec := *q.Spec
		if len(spec.Nodes) != len(d.Nodes) {
			return refuse("the servers of the request are not the item's")
		}
		for _, n := range d.Nodes {
			id, ok := p.adoptedNodeID(s, n.Node)
			if !ok {
				return refuse("the node " + n.Node + " of " + tenant + " is not adopted yet")
			}
			if !slices.ContainsFunc(spec.Nodes, func(x imagebuild.NodeRoot) bool { return x.Node == id && x.Root.ID == n.Root }) {
				return refuse("the request does not name the storage " + n.Root + " of node " + n.Node)
			}
		}
		want := spec
		want.Schema, want.Tenant, want.Nodes = 1, d.Tenant, spec.Nodes
		want.Concurrency, want.Seconds, want.CPUMillis, want.MemoryBytes, want.WorkspaceBytes, want.CacheBytes = d.Concurrency, d.Seconds, d.CPUMillis, d.MemoryBytes, d.WorkspaceBytes, d.CacheBytes
		want.Registry, want.Platforms, want.BuilderImage, want.Cleanup = d.Registry, d.Platforms, d.BuilderImage, d.Cleanup
		if !buildJSONEqual(want, spec) || spec.Validate(p.Cluster) != nil {
			return refuse("the request does not say what the item of " + tenant + " says")
		}
		if why, _ := p.checkBuildPolicy(s, c, b, op, spec); why != "" {
			return refuse(tenant + ": " + why)
		}
		provenance := provenanceOf(a, "", buildPolicyContent(spec))
		r.Spec, r.Deleted, r.Definition, r.Adopted = spec, false, op, &provenance
	}
	r.Revision++
	r.Origin = op
	return r, found, nil, state.Applied
}

// checkBuildPolicy is what a new build policy has to hold, whether it is set
// or adopted. why is empty when it holds; forbidden marks a refusal of
// authority rather than of content.
func (p Policy) checkBuildPolicy(s state.State, c access.Catalog, b ImageBuildCatalog, op UserOperation, spec imagebuild.Policy) (why string, forbidden bool) {
	if b.storedBytes(spec.Tenant) > spec.CacheBytes {
		return "the tenant's stored build data exceeds the cache size", false
	}
	if _, err := c.CheckImageRefTrust(spec.Tenant, spec.BuilderImage); err != nil {
		return "the builder image is not trusted for the tenant", true
	}
	registries, err := p.Registries(s)
	if err != nil {
		return "the registries cannot be read", true
	}
	entry, ok := registries.Entry(spec.Tenant, spec.Registry)
	if !ok || entry.Deleted {
		return "the build registry is not recorded", false
	}
	for _, n := range spec.Nodes {
		if p.buildRootCurrent(s, c, op.Session, op.At, spec.Tenant, n.Root) != nil {
			return "a storage root of the policy is not current or not allowed", true
		}
	}
	return "", false
}

// adoptBuildContext applies one "image-build-contexts" item.
func (p Policy) adoptBuildContext(s state.State, c access.Catalog, b ImageBuildCatalog, op UserOperation) (ImageBuildContextRecord, bool, map[string][]byte, state.Code) {
	var none ImageBuildContextRecord
	fail := func(w map[string][]byte, code state.Code) (ImageBuildContextRecord, bool, map[string][]byte, state.Code) {
		return none, false, w, code
	}
	refuse := func(reason string) (ImageBuildContextRecord, bool, map[string][]byte, state.Code) {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt image-build-contexts: "+reason))
	}
	var q ImageBuildContextAdopt
	if canonical(op.Change.Payload, &q) != nil || op.Change.Expected != 0 {
		return fail(nil, state.Invalid)
	}
	a := q.Item
	if w, code := checkedAdoption(a, "image-build-contexts"); code != state.Applied {
		return fail(w, code)
	}
	tenant, id, ok := strings.Cut(a.OldID, "/")
	if !ok || !validID(tenant) || !validID(id) {
		return fail(refuseAdopt(AdoptDigestMismatch, "adopt image-build-contexts: "+a.OldID+" is not tenant/context"))
	}
	r, found := b.Context(tenant, id)
	var rec *adoptedSetting
	if found && r.Adopted != nil {
		rec = r.Adopted.record(r.Deleted || writtenDigest(r.Spec) != r.Adopted.Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the build context "+a.OldID)
	switch {
	case verdict == settingRefused:
		return fail(w, code)
	case verdict == settingNew && found && !r.Deleted:
		return fail(refuseAdopt(AdoptExists, "adopt image-build-contexts: the context "+a.OldID+" already exists"))
	case r.Revision == math.MaxUint64:
		return fail(nil, state.Invalid)
	}
	if len(a.Data) == 0 {
		if q.Spec != nil {
			return fail(nil, state.Invalid)
		}
		if b.versionRemains(tenant, id) {
			return refuse("a build version of " + a.OldID + " remains")
		}
		if r.DataGeneration == 0 {
			r.DataGeneration = r.Revision
		}
		r.Deleted, r.Adopted = true, nil
	} else {
		var d BuildContextAdoption
		if !strictAdoptData(a.Data, &d) || d.Tenant != tenant || d.ID != id || q.Spec == nil {
			return fail(refuseAdopt(AdoptDigestMismatch, "adopt image-build-contexts: the item's data is not the context "+a.OldID))
		}
		if _, ok := c.Tenant(tenant); !ok {
			return refuse("the tenant " + tenant + " is not adopted yet")
		}
		node, ok := p.adoptedNodeID(s, d.Root.Node)
		if !ok {
			return refuse("the node " + d.Root.Node + " of " + a.OldID + " is not adopted yet")
		}
		spec := *q.Spec
		want := imagebuild.ContextSpec{Tenant: d.Tenant, ID: d.ID, Kind: d.Kind, Root: spec.Root, Dockerfile: d.Dockerfile, Arguments: d.Arguments,
			Secrets: d.Secrets, Repository: d.Repository, Tags: d.Tags, Platforms: d.Platforms, Git: d.Git}
		if spec.Root.Node != node || spec.Root.ID != d.Root.Root || !buildJSONEqual(want, spec) || spec.Validate() != nil {
			return refuse("the request does not say what the item of " + a.OldID + " says")
		}
		if len(d.Secrets) != 0 {
			vault, err := p.Vault(s)
			if err != nil {
				return fail(nil, state.Invalid)
			}
			for _, m := range d.Secrets {
				tree, have := vault.Trees[m.Realm]
				if have {
					_, have = tree.Object(m.Secret)
				}
				if !have {
					return refuse("the secret " + m.Realm + "/" + m.Secret + " of " + a.OldID + " is not adopted yet")
				}
			}
		}
		// A context removed and made again in the old cluster with another
		// root or kind arrives as one replacement (or follows a take back):
		// with no build version left it is a delete and a create.
		recreated := found && (r.Deleted || verdict == settingReplace) && (r.Spec.Root != spec.Root || r.Spec.Kind != spec.Kind) && !b.versionRemains(tenant, id)
		if why := p.checkBuildContext(s, c, b, op, r, found && !recreated, spec); why != "" {
			return refuse(a.OldID + ": " + why)
		}
		if !found || r.Deleted || recreated {
			r.DataGeneration = r.Revision + 1
		} else if r.DataGeneration == 0 {
			r.DataGeneration = r.Revision
		}
		provenance := provenanceOf(a, "", spec)
		r.Spec, r.Deleted, r.Definition, r.Adopted = spec.Own(), false, op, &provenance
		r.GitObservation = nil
	}
	r.Revision++
	r.Origin = op
	return r, found, nil, state.Applied
}

func (b ImageBuildCatalog) versionRemains(tenant, context string) bool {
	return slices.ContainsFunc(b.Versions, func(v ImageBuildVersionRecord) bool {
		return v.Tenant == tenant && v.Context == context && !v.Deleted
	})
}

// checkBuildContext is what a new context definition has to hold, whether it
// is put or adopted. why is empty when it holds.
func (p Policy) checkBuildContext(s state.State, c access.Catalog, b ImageBuildCatalog, op UserOperation, r ImageBuildContextRecord, found bool, spec imagebuild.ContextSpec) (why string) {
	policy, ok := b.Policy(spec.Tenant)
	if !ok || policy.Deleted || !spec.Under(policy.Spec) || p.buildRootCurrent(s, c, op.Session, op.At, spec.Tenant, spec.Root) != nil {
		return "the context is not under the tenant's build policy or its root is not current"
	}
	if found && (r.Spec.Root != spec.Root || r.Spec.Kind != spec.Kind) {
		return "the context's root or kind cannot change"
	}
	return ""
}

// AdoptedImageBuildPolicies lists the policies registered from an export.
func (p Policy) AdoptedImageBuildPolicies(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.ImageBuilds(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range b.Policies {
		if r.Adopted != nil && !r.Deleted {
			out[r.Adopted.OldID] = AdoptedItem{Digest: r.Adopted.ExportDigest, NewID: r.Spec.Tenant}
		}
	}
	return out, nil
}

// AdoptedImageBuildContexts lists the contexts registered from an export.
func (p Policy) AdoptedImageBuildContexts(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.ImageBuilds(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range b.Contexts {
		if r.Adopted != nil && !r.Deleted {
			out[r.Adopted.OldID] = AdoptedItem{Digest: r.Adopted.ExportDigest, NewID: r.Spec.Tenant + "/" + r.Spec.ID}
		}
	}
	return out, nil
}
