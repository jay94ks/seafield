// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func buildChangeSelection(change Change) (tenant, node string, err error) {
	switch change.Action {
	case ImageBuildCachePruneAction:
		var q ImageBuildCachePruneChange
		if canonical(change.Payload, &q) != nil || !q.Valid() {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, q.Node, nil
	case "publish-build-zip":
		var q ImageBuildZIPPublish
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.Context) || !q.Saved.Valid() || q.Saved.Scope.Tenant != q.Tenant || q.Saved.Scope.Context != q.Context {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, q.Saved.Scope.Root.Node, nil
	case "publish-build-git":
		var q ImageBuildGitPublish
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.Context) || !q.Saved.Valid() || q.Saved.Scope.Tenant != q.Tenant || q.Saved.Scope.Context != q.Context {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, q.Saved.Scope.Root.Node, nil
	case "publish-build-draft":
		var q ImageBuildDraftPublish
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.Context) || !q.Frozen.Valid() || q.Frozen.Scope.Tenant != q.Tenant || q.Frozen.Scope.Context != q.Context {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, q.Frozen.Scope.Root.Node, nil
	case "begin-image-build":
		var q ImageBuildJobStart
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.ID) || !validID(q.Context) || q.Version == ([32]byte{}) || q.Snapshot == ([32]byte{}) || q.At == 0 {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, "", nil
	case "cancel-image-build", "delete-image-build-job":
		var q ImageBuildJobSelection
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.ID) {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, "", nil
	case "delete-build-version":
		var q ImageBuildVersionSelection
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || q.ID == ([32]byte{}) {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, "", nil
	case "set-image-build-policy":
		var q ImageBuildPolicyPut
		if canonical(change.Payload, &q) != nil {
			return "", "", access.ErrInvalid
		}
		return q.Spec.Tenant, "", nil
	case AdoptImageBuildPolicyAction:
		var q ImageBuildPolicyAdopt
		if canonical(change.Payload, &q) != nil || !validID(q.Item.OldID) {
			return "", "", access.ErrInvalid
		}
		return q.Item.OldID, "", nil
	case AdoptImageBuildContextAction:
		var q ImageBuildContextAdopt
		tenant, _, ok := "", "", false
		if canonical(change.Payload, &q) == nil {
			tenant, _, ok = strings.Cut(q.Item.OldID, "/")
		}
		if !ok || !validID(tenant) {
			return "", "", access.ErrInvalid
		}
		return tenant, "", nil
	case "put-build-context":
		var q ImageBuildContextPut
		if canonical(change.Payload, &q) != nil || q.Spec.Validate() != nil {
			return "", "", access.ErrInvalid
		}
		return q.Spec.Tenant, q.Spec.Root.Node, nil
	case "delete-image-build-policy", "delete-build-context":
		var q ImageBuildSelection
		if canonical(change.Payload, &q) != nil || !validID(q.Tenant) || change.Action == "delete-build-context" && !validID(q.ID) || change.Action == "delete-image-build-policy" && q.ID != "" {
			return "", "", access.ErrInvalid
		}
		return q.Tenant, "", nil
	}
	return "", "", access.ErrInvalid
}
func (p Policy) authorizeImageBuild(c access.Catalog, op UserOperation) error {
	tenant, node, err := buildChangeSelection(op.Change)
	if err != nil || !validID(tenant) || c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	if op.Change.Action == AdoptImageBuildPolicyAction || op.Change.Action == AdoptImageBuildContextAction {
		// The tenant may not be adopted yet: the reducer says so.
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
	}
	if op.Change.Action == "cancel-image-build" || op.Change.Action == "delete-image-build-job" || op.Change.Action == "delete-build-version" || op.Change.Action == "delete-build-context" || op.Change.Action == "delete-image-build-policy" {
		return c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, tenant, access.ManageRegistry)
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, tenant, access.ManageRegistry, node)
}
func (p Policy) buildRootCurrent(s state.State, c access.Catalog, session access.Session, at int64, tenant string, ref nodestorage.Reference) error {
	if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.ManageRegistry, ref.Node) != nil {
		return access.ErrDenied
	}
	return p.buildRootPlacement(s, c, session.User, tenant, ref)
}

// Callers must establish that this exact grant belongs to a committed origin.
func (p Policy) buildRootAccepted(s state.State, c access.Catalog, session access.Session, acceptedAt int64, tenant string, ref nodestorage.Reference) error {
	if c.AuthorizeAccepted(session, p.Cluster, acceptedAt, tenant, access.ManageRegistry, ref.Node) != nil {
		return access.ErrDenied
	}
	return p.buildRootPlacement(s, c, session.User, tenant, ref)
}

func (p Policy) buildRootPlacement(s state.State, c access.Catalog, user, tenant string, ref nodestorage.Reference) error {
	owner, err := p.workNodeOwner(s, ref.Node)
	if err != nil || owner != ref.Key {
		return access.ErrDenied
	}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return err
	}
	root, err := roots.CanBuild(c, user, tenant, ref.Node, ref.ID, ref.Generation)
	if err != nil || root.Reference(p.Cluster) != ref {
		return access.ErrDenied
	}
	return nil
}

// StoredBytes is the room the tenant's published archives take.
func (b ImageBuildCatalog) StoredBytes(tenant string) int64 { return b.storedBytes(tenant) }

func (b ImageBuildCatalog) storedBytes(tenant string) int64 {
	var n int64
	for _, r := range b.Uploads {
		if r.Scope.Tenant == tenant && r.Reclaimed == nil {
			n += r.Scope.Length
		}
	}
	return n
}
func (p Policy) reduceImageBuilds(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind == state.ModuleReport {
		if _, _, err := p.imageBuildCacheAutomaticReport(s, cmd); err == nil {
			return p.reduceImageBuildCacheAutomatic(s, cmd)
		}
		if _, _, err := p.imageBuildAutomaticGitReport(s, cmd); err == nil {
			return p.reduceImageBuildAutomaticGit(s, cmd)
		}
		if _, _, err := p.imageBuildGitObservationReport(s, cmd); err == nil {
			return p.reduceImageBuildGitObservation(s, cmd)
		}
		if _, _, err := p.imageBuildCachePruneReport(s, cmd); err == nil {
			return p.reduceImageBuildCachePruneReport(s, cmd)
		}
		if _, _, err := p.imageBuildJobReport(s, cmd); err == nil {
			return p.reduceImageBuildJobReport(s, cmd)
		}
		return p.reduceImageBuildOwner(s, cmd)
	}
	if (cmd.Kind != state.Module && cmd.Kind != state.ModuleUpload) || !strings.HasPrefix(cmd.Actor, "user/") {
		return nil, state.Forbidden
	}
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	p = current
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(c, cmd, false)
	if err != nil || op.At <= 0 || p.authorizeImageBuild(c, op) != nil {
		return nil, state.Forbidden
	}
	b, err := p.ImageBuilds(s)
	if err != nil {
		return nil, state.Invalid
	}
	writes := map[string][]byte{}
	put := func(kind, tenant, id string, value any) bool {
		return writeBuildRecord(writes, kind, tenant, id, value) == nil
	}
	switch op.Change.Action {
	case ImageBuildCachePruneAction:
		var code state.Code
		b, code = p.reduceImageBuildCachePrune(s, b, op, writes)
		if code != state.Applied {
			return nil, code
		}
	case "begin-image-build", "cancel-image-build", "delete-image-build-job":
		var code state.Code
		b, code = p.reduceImageBuildJob(s, b, op, writes)
		if code != state.Applied {
			return nil, code
		}
	case "delete-build-version":
		var q ImageBuildVersionSelection
		if canonical(op.Change.Payload, &q) != nil {
			return nil, state.Invalid
		}
		v, ok := b.Version(q.Tenant, q.ID)
		if !ok || v.Deleted {
			return state.Refuse("no such build version")
		}
		if v.Number != op.Change.Expected {
			return nil, state.ConditionFailed
		}
		if b.VersionUsed(q.Tenant, q.ID) {
			return state.Refuse("the build version is in use")
		}
		v.Deleted, v.DeletedBy = true, &op
		if !put("version", q.Tenant, buildVersionName(q.ID), v) {
			return nil, state.Invalid
		}
	case "set-image-build-policy", "delete-image-build-policy":
		var spec imagebuild.Policy
		var tenant string
		if op.Change.Action == "set-image-build-policy" {
			var q ImageBuildPolicyPut
			if canonical(op.Change.Payload, &q) != nil || q.Spec.Validate(p.Cluster) != nil {
				return nil, state.Invalid
			}
			spec, tenant = q.Spec, q.Spec.Tenant
		} else {
			var q ImageBuildSelection
			_ = canonical(op.Change.Payload, &q)
			tenant = q.Tenant
		}
		r, found := b.Policy(tenant)
		if r.Revision != op.Change.Expected || r.Revision == math.MaxUint64 {
			return nil, state.ConditionFailed
		}
		if op.Change.Action == "delete-image-build-policy" {
			if !found || r.Deleted {
				return state.Refuse("no build policy for the tenant")
			}
			for _, ctx := range b.Contexts {
				if ctx.Spec.Tenant == tenant && !ctx.Deleted {
					return state.Refuse("a build context of the tenant remains")
				}
			}
			r.Deleted = true
		} else {
			if why, forbidden := p.checkBuildPolicy(s, c, b, op, spec); forbidden {
				return nil, state.Forbidden
			} else if why != "" {
				return state.Refuse(why)
			}
			r.Spec, r.Deleted, r.Definition = spec, false, op
		}
		r.Revision++
		r.Origin = op
		if !found {
			b.Policies = append(b.Policies, r)
		}
		if !put("policy", tenant, "policy", r) {
			return nil, state.Invalid
		}
	case "put-build-context", "delete-build-context":
		var q ImageBuildContextPut
		var selection ImageBuildSelection
		if op.Change.Action == "put-build-context" {
			if canonical(op.Change.Payload, &q) != nil || q.Spec.Validate() != nil {
				return nil, state.Invalid
			}
			selection = ImageBuildSelection{q.Spec.Tenant, q.Spec.ID}
		} else {
			_ = canonical(op.Change.Payload, &selection)
		}
		r, found := b.Context(selection.Tenant, selection.ID)
		if r.Revision != op.Change.Expected || r.Revision == math.MaxUint64 {
			return nil, state.ConditionFailed
		}
		if op.Change.Action == "delete-build-context" {
			if !found || r.Deleted {
				return state.Refuse("no such build context")
			}
			if r.DataGeneration == 0 {
				r.DataGeneration = r.Revision
			}
			for _, v := range b.Versions {
				if v.Tenant == selection.Tenant && v.Context == selection.ID && !v.Deleted {
					return state.Refuse("a build version of the context remains")
				}
			}
			r.Deleted = true
		} else {
			if why := p.checkBuildContext(s, c, b, op, r, found, q.Spec); why != "" {
				return state.Refuse(why)
			}
			if !found || r.Deleted {
				r.DataGeneration = r.Revision + 1
			} else if r.DataGeneration == 0 {
				r.DataGeneration = r.Revision
			}
			r.Spec, r.Deleted, r.Definition = q.Spec.Own(), false, op
			r.GitObservation = nil // A new definition needs its own source observation.
		}
		r.Revision++
		r.Origin = op
		if !found {
			b.Contexts = append(b.Contexts, r)
		}
		if !put("context", selection.Tenant, selection.ID, r) {
			return nil, state.Invalid
		}
	case AdoptImageBuildPolicyAction:
		r, found, refused, code := p.adoptBuildPolicy(s, c, b, op)
		if code != state.Applied {
			return refused, code
		}
		tenant, _, _ := buildChangeSelection(op.Change)
		if !found {
			b.Policies = append(b.Policies, r)
		} else {
			b.Policies[slices.IndexFunc(b.Policies, func(x ImageBuildPolicyRecord) bool { return x.Spec.Tenant == tenant })] = r
		}
		if !put("policy", tenant, "policy", r) {
			return nil, state.Invalid
		}
	case AdoptImageBuildContextAction:
		r, found, refused, code := p.adoptBuildContext(s, c, b, op)
		if code != state.Applied {
			return refused, code
		}
		if !found {
			b.Contexts = append(b.Contexts, r)
		} else {
			b.Contexts[slices.IndexFunc(b.Contexts, func(x ImageBuildContextRecord) bool { return x.Spec.Tenant == r.Spec.Tenant && x.Spec.ID == r.Spec.ID })] = r
		}
		if !put("context", r.Spec.Tenant, r.Spec.ID, r) {
			return nil, state.Invalid
		}
	case "publish-build-draft":
		if code := p.publishBuildDraft(s, c, &b, op, put); code != state.Applied {
			return nil, code
		}
	case "publish-build-zip":
		if refusal, code := p.publishBuildZIP(s, c, &b, op, put); code != state.Applied {
			return refusal, code
		}
	case "publish-build-git":
		if code := p.publishBuildGit(s, c, &b, op, put); code != state.Applied {
			return nil, code
		}
	default:
		return nil, state.Invalid
	}
	if !b.makeRoom(writes) {
		return state.Refuse("the build records are full of builds still running or in use")
	}
	raw, err := b.root(p.Cluster)
	if err != nil {
		return state.Refuse("the build records are too large")
	}
	writes[ImageBuildKey] = raw
	return writes, state.Applied
}

// validateImageBuildState validates retained ownership on restore and whenever
// a row changes. Unchanged original signatures are not rechecked for each part.
func (p Policy) validateImageBuildState(before, after state.State) error {
	b, err := p.ImageBuilds(after)
	if err != nil {
		return err
	}
	if err := p.validateImageBuildSecretRefs(after, b); err != nil {
		return err
	}
	if err := p.validateImageBuildSourceRefs(after, b); err != nil {
		return err
	}
	return p.validateImageBuildChanges(before, after, b)
}

// imageBuildViews is the part of validateImageBuildState that reads only
// after (a stage of its own, devel/design/incremental-validation.md 3.1).
func (p Policy) imageBuildViews(after state.State) (ImageBuildCatalog, error) {
	b, err := p.ImageBuilds(after)
	if err != nil {
		return b, err
	}
	if err := p.validateImageBuildSecretRefs(after, b); err != nil {
		return b, err
	}
	return b, p.validateImageBuildSourceRefs(after, b)
}

// imageBuildChangesTouched says whether any record or slot differs between
// before and after. When none does, validateImageBuildChanges checks
// nothing: it only looks at objects that differ.
func imageBuildChangesTouched(before, after state.State) bool {
	return before.ObjectsMark(ImageBuildKey+"/records/") != after.ObjectsMark(ImageBuildKey+"/records/") || before.ObjectsMark(ImageBuildKey+"/slots/") != after.ObjectsMark(ImageBuildKey+"/slots/")
}

// validateImageBuildChanges checks each record and slot that differs from
// before against the catalog b of after.
func (p Policy) validateImageBuildChanges(before, after state.State, b ImageBuildCatalog) error {
	for key, obj := range after.Objects(ImageBuildKey + "/records/") {
		if !obj.Present || before.Object(key) == obj {
			continue
		}
		switch {
		case strings.Contains(key, "/records/cache-prune/") || strings.Contains(key, "/records/cache-automatic/"):
			var r ImageBuildCachePruneRecord
			if canonical([]byte(obj.Value), &r) != nil || validateImageBuildCachePrune(b, r, p.Cluster, true) != nil {
				return ErrCatalog
			}
		case strings.Contains(key, "/records/job/"):
			var r ImageBuildJobRecord
			_ = canonical([]byte(obj.Value), &r)
			if validateImageBuildJob(r, p.Cluster) != nil {
				return ErrCatalog
			}
		case strings.Contains(key, "/records/policy/"):
			var r ImageBuildPolicyRecord
			_ = canonical([]byte(obj.Value), &r)
			defined, definedOK := policyOrigin(r.Definition.Change)
			origin, originOK := policyOrigin(r.Origin.Change)
			if r.Definition.VerifyOriginal(p.Cluster) != nil || r.Origin.VerifyOriginal(p.Cluster) != nil || !definedOK || !originOK || defined.deleted || !buildJSONEqual(defined.policy, r.Spec) || !defined.adopted && r.Definition.Change.Expected >= r.Revision || !origin.follows(r.Origin.Change, r.Revision) || r.Deleted != origin.deleted {
				return ErrCatalog
			}
		case strings.Contains(key, "/records/context/"):
			var r ImageBuildContextRecord
			_ = canonical([]byte(obj.Value), &r)
			if r.DataGeneration > r.Revision || !validImageBuildGitObservation(r, p.Cluster) {
				return ErrCatalog
			}
			if oldObject := before.Object(key); oldObject.Present {
				var old ImageBuildContextRecord
				if canonical([]byte(oldObject.Value), &old) != nil {
					return ErrCatalog
				}
				if old.Revision == r.Revision {
					if old.DataGeneration != r.DataGeneration {
						return ErrCatalog
					}
				} else {
					want := old.DraftGeneration()
					// An adoption may also replace a context by another of
					// the same name (adoptBuildContext).
					if origin, _ := contextOrigin(r.Origin.Change); !origin.deleted && (old.Deleted || origin.adopted && (old.Spec.Root != r.Spec.Root || old.Spec.Kind != r.Spec.Kind)) {
						want = r.Revision
					}
					if r.DataGeneration != want {
						return ErrCatalog
					}
				}
			}

			defined, definedOK := contextOrigin(r.Definition.Change)
			origin, originOK := contextOrigin(r.Origin.Change)
			if r.Definition.VerifyOriginal(p.Cluster) != nil || r.Origin.VerifyOriginal(p.Cluster) != nil || !definedOK || !originOK || defined.deleted || !buildJSONEqual(defined.context, r.Spec) || !defined.adopted && r.Definition.Change.Expected >= r.Revision || !origin.follows(r.Origin.Change, r.Revision) || r.Deleted != origin.deleted {
				return ErrCatalog
			}
		case strings.Contains(key, "/records/upload/"):
			var r ImageBuildUploadRecord
			_ = canonical([]byte(obj.Value), &r)
			if r.Reclaimed != nil && (!r.Reclaimed.Valid(r.Scope, r.Version) || b.ArtifactReferenced(r)) {
				return ErrCatalog
			}
			context, exists := b.Context(r.Scope.Tenant, r.Scope.Context)
			if !exists || !validGeneratedBuildUpload(r, context, p.Cluster) {
				return ErrCatalog
			}
		case strings.Contains(key, "/records/version/"):
			var r ImageBuildVersionRecord
			_ = canonical([]byte(obj.Value), &r)
			u, ok := b.Upload(r.Tenant, r.Upload)
			if !ok || u.Version != r.ID || u.Scope.Context != r.Context || !r.Fact.Valid(u.Scope) || !validBuildVersionOrigin(r, u, p.Cluster) {
				return ErrCatalog
			}
			if r.Deleted != (r.DeletedBy != nil || r.Retired) || r.Retired && r.DeletedBy != nil {
				return ErrCatalog
			}
			if r.DeletedBy != nil {
				var selection ImageBuildVersionSelection
				if r.DeletedBy.VerifyOriginal(p.Cluster) != nil || r.DeletedBy.Change.Action != "delete-build-version" || r.DeletedBy.Change.Expected != r.Number || canonical(r.DeletedBy.Change.Payload, &selection) != nil || selection.Tenant != r.Tenant || selection.ID != r.ID {
					return ErrCatalog
				}
			}
		}
	}
	for _, ctx := range b.Contexts {
		var last uint64
		seen := map[uint64]bool{}
		for _, v := range b.Versions {
			if v.Tenant == ctx.Spec.Tenant && v.Context == ctx.Spec.ID {
				if seen[v.Number] {
					return ErrCatalog
				}
				seen[v.Number] = true
				last = max(last, v.Number)
			}
		}
		if last != ctx.NextVersion {
			return ErrCatalog
		}
	}
	for _, u := range b.Uploads {
		if _, ok := b.Context(u.Scope.Tenant, u.Scope.Context); !ok {
			return ErrCatalog
		}
		// An unchanged archive still reserves its original automatic job.
		// Checking only modified, present records misses a deleted counterpart.
		if u.Automatic != nil {
			job, ok := b.Job(u.Scope.Tenant, u.Scope.Upload)
			if !ok || job.Run.Spec.Version != u.Version || !buildJSONEqual(job.Automatic, u.Automatic) || !buildJSONEqual(job.Origin, u.Begin) {
				return ErrCatalog
			}
		}
		v, ok := b.Version(u.Scope.Tenant, u.Version)
		if !ok || v.Upload != u.Scope.Upload || v.Context != u.Scope.Context {
			return ErrCatalog
		}
	}
	for _, r := range b.Jobs {
		v, ok := b.Version(r.Run.Spec.Tenant, r.Run.Spec.Version)
		if !ok || v.Context != r.Run.Spec.Context.ID || v.Number != r.Run.Spec.Number || !buildJSONEqual(v.Fact, r.Run.Spec.Seal) || !r.Deleted && v.Deleted {
			return ErrCatalog
		}
		u, ok := b.Upload(r.Run.Spec.Tenant, v.Upload)
		if !ok || u.Scope != r.Run.Spec.Scope || !r.Deleted && u.Reclaimed != nil {
			return ErrCatalog
		}
		if r.Automatic != nil && (!buildJSONEqual(u.Automatic, r.Automatic) || !buildJSONEqual(u.Begin, r.Origin)) {
			return ErrCatalog
		}
	}
	return nil
}
func buildJSONEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// imageBuildBook is the ImageBuildKey book (books.go).
var imageBuildBook = Book{
	Key: ImageBuildKey,
	Actions: []string{
		ImageBuildCachePruneAction, "begin-image-build", "cancel-image-build", "delete-image-build-job",
		"delete-build-version", "set-image-build-policy", "delete-image-build-policy",
		"put-build-context", "delete-build-context", "publish-build-draft", "publish-build-git",
		"publish-build-zip", AdoptImageBuildPolicyAction, AdoptImageBuildContextAction,
	},
	Authorize:   catalogScope(Policy.authorizeImageBuild),
	OwnScope:    true,
	AdmitReport: Policy.admitImageBuildReport,
	ReportOnly:  true,
	Reduce:      Policy.reduceImageBuilds,
}

// admitImageBuildReport admits a node report on ImageBuildKey before it is proposed.
func (p Policy) admitImageBuildReport(s state.State, cmd state.Command) error {
	if _, _, err := p.imageBuildCacheAutomaticReport(s, cmd); err == nil {
		return nil
	}
	if _, _, err := p.imageBuildAutomaticGitReport(s, cmd); err == nil {
		return nil
	}
	if _, _, err := p.imageBuildGitObservationReport(s, cmd); err == nil {
		return nil
	}
	if _, _, err := p.imageBuildCachePruneReport(s, cmd); err == nil {
		return nil
	}
	if _, _, err := p.imageBuildJobReport(s, cmd); err == nil {
		return nil
	}
	_, _, err := p.imageBuildOwnerReport(s, cmd)
	return err
}
