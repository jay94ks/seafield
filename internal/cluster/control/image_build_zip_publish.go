// SPDX-License-Identifier: Apache-2.0

package control

import (
	"math"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// ImageBuildZIPPublish makes the context ZIP a builder node keeps a new
// version of an upload context.
type ImageBuildZIPPublish struct {
	Tenant, Context string
	Saved           imagebuild.SavedZIP
}

// publishBuildZIP accepts the saved ZIP only from the user who sent it, for the
// context it was sent for, while the evidence has not expired and the context,
// policy and builder node key are still the ones it was saved under. One saved
// ZIP makes one version.
func (p Policy) publishBuildZIP(s state.State, c access.Catalog, b *ImageBuildCatalog, op UserOperation, put func(string, string, string, any) bool) (map[string][]byte, state.Code) {
	pub, valid := generatedBuildPublication(op)
	if !valid || pub.Kind != "upload" || pub.Scope.Cluster != p.Cluster || op.Change.Expected != pub.Expected || op.At <= 0 || uint64(op.At) < pub.CreatedAt || uint64(op.At) >= pub.ExpiresAt {
		return nil, state.Invalid
	}
	context, ok := b.Context(pub.Scope.Tenant, pub.Scope.Context)
	policy, configured := b.Policy(pub.Scope.Tenant)
	switch {
	case !ok || context.Deleted || context.Spec.Kind != "upload":
		return state.Refuse("no upload build context for the saved ZIP")
	case !configured || policy.Deleted || !context.Spec.Under(policy.Spec) || context.NextVersion == math.MaxUint64:
		return state.Refuse("the build context cannot take a new version under the tenant's build policy")
	case pub.Scope.Root != context.Spec.Root || pub.Scope.ContextRevision != context.Revision || pub.Scope.PolicyRevision != policy.Revision || pub.Scope.Dockerfile != context.Spec.Dockerfile || pub.Scope.ExpandedLimit != policy.Spec.WorkspaceBytes:
		return state.Refuse("the build context or policy changed after the ZIP was saved; send it again")
	case p.buildRootCurrent(s, c, op.Session, op.At, pub.Scope.Tenant, pub.Scope.Root) != nil:
		return state.Refuse("the builder node's storage is not current")
	}
	if code := publishBuildArchive(b, context, policy, op, pub.Scope, pub.Fact, "", put); code != state.Applied {
		return nil, code
	}
	return nil, state.Applied
}
