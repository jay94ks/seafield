// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// AppPlanRequest is an authenticated read-only request. Large reply artifacts
// are paged with a fixed digest; changing current policy cannot mix two plans.
type AppPlanRequest struct {
	Standalone                *StandaloneDefinition `json:",omitempty"`
	SourceEnvelope            bool                  `json:",omitempty"` // User stream framing only; cleared after authenticated body decode
	PrepareSources            bool                  `json:",omitempty"`
	SourceProvider            *[32]byte             `json:",omitempty"`
	Move                      *AppMovePlanRequest   `json:",omitempty"`
	Document                  []byte
	Project, Deployment, Node string
	Part                      int
	Digest                    [32]byte
	External                  map[string]map[string]deployment.NetworkBinding `json:",omitempty"`
	Diff                      bool                                            `json:",omitempty"`
	// ReplaceAll asks the plan to replace everything at once when the change
	// cannot be rolled node by node (needs the cluster's app-replace-all).
	ReplaceAll bool `json:",omitempty"`
	// Prune asks the diff to remove what left the file; a deploy asks the
	// same in its begin-app.
	Prune          bool                          `json:",omitempty"`
	CheckerSources map[string]checker.SourceFact `json:",omitempty"`
}
type AppPlanPart struct {
	Digest [32]byte
	Length int
	Part   int
	Data   []byte
}

// AppDiff is a read-only comparison against the same committed inventory used
// by Begin. A diff neither reserves resources nor authorizes a later mutation.
type AppDiff struct {
	Schema                          uint8
	Tenant, App, Deployment         string
	RootRevision, InventoryRevision uint64
	Plan                            [32]byte
	Changes                         []deployment.Change
	SecretEnvRequiresNewGeneration  []string                    `json:",omitempty"`
	Replacement                     *deployment.ReplacementPlan `json:",omitempty"`
	// IgnoredAutomationRoutes: "ROUTE HOSTPREFIX" of ingress routes at or
	// under /.well-known/acme-challenge; certificate automation keeps that
	// path for registered-domain hosts, so they are ignored there (warning).
	IgnoredAutomationRoutes []string `json:",omitempty"`
	// ExitChecksWithoutProbes: services with a check of phase exit while
	// both exit-resolve and exit-connect are off for the tenant (warning).
	ExitChecksWithoutProbes []string `json:",omitempty"`
	// MissingWaitTargets: wait_for entries that name an app or a service
	// that is not there (warning); a start waits until it is and is healthy.
	MissingWaitTargets []deployment.ServiceWait `json:",omitempty"`
	// WaitingHosts: route hosts under cluster-level domains that are not yet
	// approved for this tenant; they deploy but take no traffic until a
	// system administrator approves them (sfcli domain requests).
	WaitingHosts []string `json:",omitempty"`
	// IngressSlots are the ingress tree slots the deploy adds, changes or
	// removes (its Auto sync); unchanged slots are left out.
	IngressSlots []AppIngressSlotChange `json:",omitempty"`
}

func DecodeAppDiff(raw []byte) (AppDiff, error) {
	var d AppDiff
	if len(raw) > deployment.ArtifactMaxBytes || canonical(raw, &d) != nil || d.Schema != 1 || d.Tenant == "" || d.App == "" || d.Deployment == "" || d.Plan == ([32]byte{}) {
		return AppDiff{}, ErrCatalog
	}
	if d.Replacement != nil && !d.Replacement.Valid(d.Tenant, d.App) {
		return AppDiff{}, ErrCatalog
	}
	return d, nil
}

// AppPlanOptions are what a plan depends on that the committed state does
// not hold: the answering node's view of the cluster.
type AppPlanOptions struct {
	// NoIngressWeights refuses x-sfc.ingress weights. sfcd 0.1.0 never
	// sets it (weights are the 0.1.0 baseline); kept for a later feature
	// that old and new nodes would derive differently.
	NoIngressWeights bool
	// IngressSharedRuntime is the cluster's ingress-shared-runtime feature
	// (buildinfo.AppIngressSharedRuntimeV1): the diff gives the verdict a
	// begin-app entry using it gives.
	IngressSharedRuntime bool
	// IngressRouteSet is the cluster's app-ingress-route-set feature
	// (buildinfo.AppIngressRouteSetV1): the diff gives the verdict a
	// begin-app entry using it gives.
	IngressRouteSet bool
	// IngressServiceSet is the cluster's app-ingress-service-set feature
	// (buildinfo.AppIngressServiceSetV1), used with IngressRouteSet.
	IngressServiceSet bool
	// IngressReplicaSet is the cluster's app-ingress-replica-set feature.
	IngressReplicaSet bool
	// VerifyingTakeover is the cluster's app-verifying-takeover feature.
	VerifyingTakeover bool
	// IngressLineClose is the cluster's app-ingress-line-close feature
	// (buildinfo.AppIngressLineCloseV1): the diff removes an ingress that
	// left the file.
	IngressLineClose bool
	// TakeoverAddresses is the cluster's app-takeover-addresses feature.
	TakeoverAddresses bool
	// IngressNone is the cluster's app-maintenance feature
	// (buildinfo.AppMaintenanceV1): a line may be `gateway: none`.
	IngressNone bool
	// WaveSplit is the cluster's app-wave-split feature.
	WaveSplit bool
	// WaveSplitAdded is the cluster's app-wave-split-added feature.
	WaveSplitAdded bool
	// RunOnceEdges is the cluster's app-oneshot-edge feature.
	RunOnceEdges bool
	// PruneRemoved is the cluster's app-prune-removed feature.
	PruneRemoved bool
	// ReplicaGone is the cluster's app-replica-gone feature.
	ReplicaGone bool
	// Takeover is the cluster's app-deploy-takeover feature: the plan keeps
	// off the addresses a taken over rollout's originals still use.
	Takeover bool
	// TakeoverInputs is the cluster's app-takeover-inputs feature.
	TakeoverInputs bool
	// SecretScopePins is the cluster's app-secret-scope-pins feature.
	SecretScopePins bool
	// IngressDomainPermit is the cluster's ingress-domain-permit feature
	// (buildinfo.AppIngressDomainPermitV1): the diff gives the verdict a
	// begin-app entry using it gives.
	IngressDomainPermit bool
	// MemoryBudget is the cluster's workload-memory-budget feature: nodes
	// that committed their hardware are planned against their budget.
	MemoryBudget bool
	// IngressGatewayGrant is the cluster's ingress-gateway-grant feature: an
	// ingress-only node takes no network step (AppIngressGatewayGrantV1).
	IngressGatewayGrant bool
	// NetworkRefOwnShare is the cluster's network-ref-own-share feature.
	NetworkRefOwnShare bool
	// GatewayStepNode is the cluster's app-gateway-step-node feature.
	GatewayStepNode bool
	// GatewayApproval is the cluster's app-gateway-approval feature.
	GatewayApproval bool
	// GatewayBackendGrant is the cluster's app-gateway-backend-grant feature.
	GatewayBackendGrant bool
	// ReplaceAll is the cluster's app-replace-all feature.
	ReplaceAll bool
	// IngressDefaults is the cluster's app-ingress-defaults feature.
	IngressDefaults bool
	// BindingNeeds is the cluster's app-binding-needs feature: a Task whose
	// live binding's needs differ from the plan's is planned as Replace.
	BindingNeeds bool
	// ExitCheck is the cluster's app-exit-check feature.
	ExitCheck bool
	// PauseWait is the cluster's app-pause-wait feature.
	PauseWait bool
	// WaitFor is the cluster's app-wait-for feature.
	WaitFor bool
	// SurgeDependents is the cluster's app-surge-dependents feature.
	SurgeDependents bool
	// RouteRequests is the cluster's app-route-requests feature.
	RouteRequests bool
	// ErrorRules is the cluster's app-error-rules feature.
	ErrorRules bool
	// SurgeReplan is the cluster's app-surge-replan feature.
	SurgeReplan bool
}

// AppPlanOptionsFor are the plan options of a cluster that has these
// features. A verdict the plan records must be here: begin-app compiles the
// plan again with the features its entry names (planningFeatures), and
// refuses a plan that differs.
func AppPlanOptionsFor(cluster buildinfo.Features) AppPlanOptions {
	return AppPlanOptions{
		Takeover:             cluster.Has(buildinfo.AppDeploymentTakeoverV1),
		TakeoverAddresses:    cluster.Has(buildinfo.AppTakeoverAddressesV1),
		TakeoverInputs:       cluster.Has(buildinfo.AppTakeoverInputsV1),
		SecretScopePins:      cluster.Has(buildinfo.AppSecretScopePinsV1),
		IngressSharedRuntime: cluster.Has(buildinfo.AppIngressSharedRuntimeV1),
		IngressRouteSet:      cluster.Has(buildinfo.AppIngressRouteSetV1),
		IngressDomainPermit:  cluster.Has(buildinfo.AppIngressDomainPermitV1),
		MemoryBudget:         cluster.Has(buildinfo.AppWorkloadMemoryBudgetV1),
		IngressGatewayGrant:  cluster.Has(buildinfo.AppIngressGatewayGrantV1),
		NetworkRefOwnShare:   cluster.Has(buildinfo.AppNetworkRefOwnShareV1),
		GatewayStepNode:      cluster.Has(buildinfo.AppGatewayStepNodeV1),
		GatewayApproval:      cluster.Has(buildinfo.AppGatewayApprovalV1),
		GatewayBackendGrant:  cluster.Has(buildinfo.AppGatewayBackendGrantV1),
		ReplaceAll:           cluster.Has(buildinfo.AppReplaceAllV1),
		BindingNeeds:         cluster.Has(buildinfo.AppBindingNeedsV1),
		IngressDefaults:      cluster.Has(buildinfo.AppIngressDefaultsV1),
		ExitCheck:            cluster.Has(buildinfo.AppExitCheckV1),
		PauseWait:            cluster.Has(buildinfo.AppPauseWaitV1),
		WaitFor:              cluster.Has(buildinfo.AppWaitForV1),
		SurgeDependents:      cluster.Has(buildinfo.AppSurgeDependentsV1),
		IngressLineClose:     cluster.Has(buildinfo.AppIngressLineCloseV1),
		IngressNone:          cluster.Has(buildinfo.AppMaintenanceV1),
		RouteRequests:        cluster.Has(buildinfo.AppRouteRequestsV1),
		ErrorRules:           cluster.Has(buildinfo.AppIngressErrorRulesV1),
		IngressServiceSet:    cluster.Has(buildinfo.AppIngressServiceSetV1),
		IngressReplicaSet:    cluster.Has(buildinfo.AppIngressReplicaSetV1),
		VerifyingTakeover:    cluster.Has(buildinfo.AppVerifyingTakeoverV1),
		RunOnceEdges:         cluster.Has(buildinfo.AppOneShotEdgeV1),
		PruneRemoved:         cluster.Has(buildinfo.AppPruneRemovedV1),
		ReplicaGone:          cluster.Has(buildinfo.AppReplicaGoneV1),
		WaveSplit:            cluster.Has(buildinfo.AppWaveSplitV1),
		WaveSplitAdded:       cluster.Has(buildinfo.AppWaveSplitAddedV1),
		SurgeReplan:          cluster.Has(buildinfo.AppSurgeReplanV1),
	}
}

// planFeatures puts the verdict features of a plan made with o into features.
// prune and replaceAll are what the user asked for.
func (o AppPlanOptions) planFeatures(features map[string]bool, prune, replaceAll bool) {
	if o.SecretScopePins {
		features[deployment.FeatureSecretScopePins] = true
	}
	features[deployment.FeatureIngressDomainPermit] = o.IngressDomainPermit
	features[deployment.FeatureMemoryBudget] = o.MemoryBudget
	features[deployment.FeatureIngressGatewayGrant] = o.IngressGatewayGrant
	features[deployment.FeatureNetworkRefOwnShare] = o.NetworkRefOwnShare
	features[deployment.FeatureGatewayStepNode] = o.GatewayStepNode
	features[deployment.FeatureGatewayApproval] = o.GatewayApproval
	features[deployment.FeatureGatewayBackendGrant] = o.GatewayBackendGrant
	features[deployment.FeatureIngressDefaults] = o.IngressDefaults
	features[deployment.FeatureExitCheck] = o.ExitCheck
	features[deployment.FeatureWaitFor] = o.WaitFor
	features[deployment.FeatureSurgeDependents] = o.SurgeDependents
	features[deployment.FeatureSurgeReplan] = o.SurgeReplan
	features[deployment.FeatureIngressRouteSet] = o.IngressRouteSet
	features[deployment.FeatureIngressServiceSet] = o.IngressServiceSet
	features[deployment.FeatureIngressLineClose] = o.IngressLineClose
	features[deployment.FeatureIngressNone] = o.IngressNone
	features[deployment.FeatureIngressRouteRequests] = o.RouteRequests
	features[deployment.FeatureIngressErrorRules] = o.ErrorRules
	features[deployment.FeatureRunOnceEdges] = o.RunOnceEdges
	features[deployment.FeaturePruneRemoved] = o.PruneRemoved
	features[deployment.FeaturePruneAsked] = prune
	features[deployment.FeatureWaveSplit] = o.WaveSplit
	features[deployment.FeatureWaveSplitAdded] = o.WaveSplitAdded
	features[deployment.FeatureReplaceAll] = replaceAll && o.ReplaceAll
	features[deployment.FeatureIngressReplicaSet] = o.IngressReplicaSet
	features[deployment.FeatureVerifyingTakeover] = o.VerifyingTakeover
	features[deployment.FeatureReplicaGone] = o.ReplicaGone
}

func (p Policy) PlanApp(s state.State, session access.Session, at int64, tenant string, r AppPlanRequest) (AppPlanPart, error) {
	return p.PlanAppWith(s, session, at, tenant, r, AppPlanOptions{})
}

func (p Policy) PlanAppWith(s state.State, session access.Session, at int64, tenant string, r AppPlanRequest, opt AppPlanOptions) (AppPlanPart, error) {
	if len(r.Document) > deployment.ArtifactPartBytes || r.Part < 0 {
		return AppPlanPart{}, ErrCatalog
	}
	raw, err := p.AppPlanArtifactWith(s, session, at, tenant, r, opt)
	if err != nil {
		return AppPlanPart{}, err
	}
	digest := sha256.Sum256(raw)
	if r.Part >= (len(raw)+deployment.ArtifactPartBytes-1)/deployment.ArtifactPartBytes {
		return AppPlanPart{}, ErrCatalog
	}
	start := r.Part * deployment.ArtifactPartBytes
	return AppPlanPart{digest, len(raw), r.Part, raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, nil
}

// AppPlanArtifact compiles a single authenticated read snapshot. Stream adapters
// may supply a complete bounded document after authenticating its digest/EOF;
// ordinary PlanApp retains its original per-frame input budget.
func (p Policy) AppPlanArtifact(s state.State, session access.Session, at int64, tenant string, r AppPlanRequest) ([]byte, error) {
	return p.AppPlanArtifactWith(s, session, at, tenant, r, AppPlanOptions{})
}

func (p Policy) AppPlanArtifactWith(s state.State, session access.Session, at int64, tenant string, r AppPlanRequest, opt AppPlanOptions) ([]byte, error) {
	current, err := p.Current(s)
	if err != nil {
		return nil, err
	}
	p = current
	if r.SourceEnvelope || r.Move != nil || len(r.Document) == 0 || len(r.Document) > deployment.ArtifactMaxBytes || r.Part < 0 {
		return nil, ErrCatalog
	}
	c, err := p.Catalog(s)
	if err != nil || c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, access.Deploy, "") != nil {
		return nil, access.ErrDenied
	}
	parse := deployment.ParseApp
	if r.Standalone != nil {
		parse = deployment.ParseStandalone
	}
	input, err := parse(r.Document)
	if err != nil {
		return nil, err
	}
	takeoverApp := ""
	if opt.Takeover {
		// The app the file names, as the compile below takes it.
		takeoverApp = cmp.Or(input.Name, r.Project)
	}
	ctx, err := p.appPlanningWith(s, session.User, tenant, takeoverApp, opt.TakeoverAddresses, opt.TakeoverInputs)
	if err != nil {
		return nil, err
	}
	if opt.PauseWait {
		if err = p.admitPaused(s, &ctx); err != nil {
			return nil, err
		}
	}
	ctx.Project, ctx.Deployment, ctx.DefaultNode, ctx.ExternalNetworks = r.Project, r.Deployment, r.Node, r.External
	ctx.CheckerSources = r.CheckerSources
	opt.planFeatures(ctx.Features, r.Prune, r.ReplaceAll)
	if r.ReplaceAll && !opt.ReplaceAll {
		return nil, &deployment.InputError{Code: "FEATURE_UNAVAILABLE", Path: "replace-all"}
	}
	volumeBook, err := p.Volumes(s)
	if err != nil {
		return nil, err
	}
	ctx.VolumeIntake = func(node string, owner [32]byte, bytes uint64) string {
		return volumeBook.intakeCode(s, tenant, node, owner, bytes)
	}
	if r.PrepareSources {
		if r.Diff || len(r.CheckerSources) != 0 || r.SourceProvider == nil {
			return nil, ErrCatalog
		}
		if !ctx.Features["lifecycle"] {
			return nil, &deployment.InputError{Code: "FEATURE_UNAVAILABLE", Path: "lifecycle"}
		}
		if input.Sfc.Tenant != "" && input.Sfc.Tenant != tenant {
			return nil, access.ErrDenied
		}
		input.Sfc.Tenant = tenant
		if _, err := input.ResolveLifecycle(ctx.Checkers); err != nil {
			return nil, err
		}
		program, _, err := input.LifecycleProgram()
		if err != nil {
			return nil, err
		}
		requirements := AppSourcePlan{Schema: 1, Cluster: p.Cluster, User: session.User, Tenant: tenant,
			Document: sha256.Sum256(r.Document), Sources: map[string]checker.SourceDescriptor{}}
		for alias, script := range program.Scripts {
			if script.Ref != nil {
				continue
			}
			d, err := script.Descriptor(tenant)
			if err != nil {
				return nil, err
			}
			if _, err := p.LifecycleSourcePermit(s, *r.SourceProvider, LifecycleSourcePermitRequest{Session: session, Source: d, At: at}); err != nil {
				return nil, err
			}
			requirements.Sources[alias] = d
		}
		return json.Marshal(requirements)
	}
	if r.SourceProvider != nil {
		return nil, ErrCatalog
	}
	var plan deployment.Blueprint
	if r.Standalone != nil {
		apps, e := p.readOnlyApps(s)
		if e != nil {
			return nil, e
		}
		if scope, found := apps.StandaloneScope(tenant, r.Standalone.Name); found {
			ctx.Project = scope
		} else {
			ctx.Project = deployment.StandaloneScopeName(tenant, r.Standalone.Name)
		}
		plan, err = deployment.CompileStandaloneDocument(r.Document, r.Standalone.Name, c, ctx, r.Standalone.Mode)
	} else {
		// An update keeps the app's deployment; a new app's is its name.
		if name := cmp.Or(input.Name, r.Project); ctx.Deployment == "" && name != "" {
			apps, e := p.readOnlyApps(s)
			if e != nil {
				return nil, e
			}
			if entry, exists := apps.entries[appKey(tenant, name)]; exists && entry.Standalone == nil {
				ctx.Deployment = entry.Inventory.Scope().Deployment
			}
		}
		plan, err = deployment.CompileAppDocument(r.Document, c, ctx)
		if err == nil && plan.RefOwnShare() {
			// Recorded only when the rule changes a verdict of this update.
			used := false
			apps, e := p.readOnlyApps(s)
			if e != nil {
				return nil, e
			}
			if entry, exists := apps.entries[appKey(tenant, plan.Scope().App)]; exists && entry.Standalone == nil {
				used = entry.Inventory.RefOwnShareUsed(plan)
			}
			if !used {
				ctx.Features[deployment.FeatureNetworkRefOwnShare] = false
				plan, err = deployment.CompileAppDocument(r.Document, c, ctx)
			}
		}
	}
	if err == nil {
		apps, e := p.readOnlyApps(s)
		if e != nil {
			return nil, e
		}
		if entry, exists := apps.entries[appKey(tenant, plan.Scope().App)]; exists && (entry.Standalone == nil) != (r.Standalone == nil) {
			return nil, access.ErrConflict
		}
	}
	if err != nil {
		return nil, err
	}
	// A Task replaced for what it needs from a binding, its goal unchanged,
	// surges with addresses of its own.
	if r.Standalone == nil && opt.SurgeReplan && opt.BindingNeeds {
		apps, e := p.readOnlyApps(s)
		if e != nil {
			return nil, e
		}
		if i, exists := apps.Inventory(tenant, plan.Scope().App); exists {
			i = i.WithBoundNeeds(apps.BoundNeeds(tenant, plan.Scope().App))
			plan, err = i.SurgeReplaced(plan, ctx, func(wider deployment.PlanningContext) (deployment.Blueprint, error) {
				return deployment.CompileAppDocument(r.Document, c, wider)
			})
			if err != nil {
				return nil, err
			}
		}
	}
	if err := plan.RequestsOverLimit(); err != nil {
		return nil, err
	}
	asked := r.Prune
	if asked && !opt.PruneRemoved {
		return nil, &deployment.InputError{Code: "PRUNE_NEEDS_EVERY_SERVER_UPGRADED", Path: "prune"}
	}
	// An app that follows Git keeps or removes what left the file as its
	// x-sfc.cd sync.prune says; a request cannot say otherwise.
	if policy, cd := plan.DeliveryPolicy(); cd && opt.PruneRemoved {
		if asked && !policy.Sync.Prune {
			return nil, &deployment.InputError{Code: "PRUNE_SET_BY_GIT_POLICY", Path: "x-sfc.cd.sync.prune"}
		}
		r.Prune = policy.Sync.Prune
	}
	if r.Standalone != nil {
		node := r.Node
		for _, step := range plan.Steps() {
			if step.Kind == "task" {
				node = step.Node
			}
		}
		m, e := r.Standalone.metadata(tenant, session.User, node, at)
		if e != nil {
			return nil, e
		}
		if _, cd := plan.DeliveryPolicy(); cd && m.Lifetime != "fixed" {
			return nil, &deployment.InputError{Code: "STANDALONE_CD_REQUIRES_FIXED", Path: "x-sfc.cd"}
		}
		apps, e := p.readOnlyApps(s)
		if e != nil {
			return nil, e
		}
		if _, _, exists := apps.standalone(tenant, r.Standalone.Name); !exists {
			if e = standaloneQuota(apps, tenant, session.User, node, r.Standalone.Lifetime); e != nil {
				return nil, e
			}
		}
	}
	if err := p.imageCacheBlueprintAvailable(s, plan); err != nil && !r.Diff {
		return nil, err
	}
	for _, step := range plan.Steps() {
		if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, step.Action(), plan.StepNode(step)) != nil {
			return nil, access.ErrDenied
		}
	}
	if r.Standalone != nil {
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return nil, err
		}
		if err := admitAppVolumeConsumers(plan, session.Key, ctx.Volumes, apps); err != nil {
			return nil, err
		}
	}
	{
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return nil, err
		}
		resources, err := p.Resources(s)
		if err != nil {
			return nil, err
		}
		if err := admitAppPlanLimits(plan, session.Key, resources, ctx.Volumes, apps); err != nil {
			return nil, err
		}
	}
	if err := planIngressWeights(plan, standaloneName(r), opt); err != nil {
		return nil, err
	}
	raw, err := plan.Encode()
	if err != nil {
		return nil, err
	}
	if r.Diff {
		apps, err := p.Apps(s)
		if err != nil {
			return nil, err
		}
		scope := plan.Scope()
		i, exists := apps.Inventory(tenant, scope.App)
		var revision uint64
		if exists {
			revision = i.Revision()
		} else {
			i, err = deployment.NewInventory(p.Cluster, tenant, scope.App, scope.Deployment)
			if err != nil {
				return nil, err
			}
		}
		i = i.WithIngressSharedRuntime(opt.IngressSharedRuntime).WithIngressRouteSet(opt.IngressRouteSet).WithIngressLineClose(opt.IngressLineClose).WithIngressServiceSet(opt.IngressServiceSet).WithIngressReplicaSet(opt.IngressReplicaSet)
		if opt.BindingNeeds {
			i = i.WithBoundNeeds(apps.BoundNeeds(tenant, scope.App))
		}
		if opt.Takeover {
			i = i.WithVerifyingTakeover(opt.VerifyingTakeover).WithTakeoverInputs(opt.TakeoverInputs).PreviewTakeover(plan)
			if i.TakesOver() && !opt.TakeoverAddresses && planHasAddresses(plan) {
				return nil, &deployment.InputError{Code: "TAKEOVER_NEEDS_EVERY_SERVER_UPGRADED", Path: scope.App}
			}
		}
		changes, err := i.Changes(plan, r.Prune)
		if err != nil {
			return nil, err
		}
		noteRouteRequests(changes, plan)
		replacement, err := i.DeployReplacementPlan(plan, r.Prune)
		if err != nil {
			return nil, err
		}
		// A client that did not ask to prune may be one that reads no
		// Prune field: its plan has the changes and waves all the same.
		if !asked && replacement != nil && replacement.Prune {
			shown := *replacement
			shown.Prune = false
			replacement = &shown
		}
		waiting, err := p.waitingIngressHosts(s, tenant, planIngressDeclarations(plan))
		if err != nil {
			return nil, err
		}
		slots, err := p.appIngressSlotChanges(s, plan, standaloneName(r))
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(AppDiff{Schema: 1, Tenant: tenant, App: scope.App, Deployment: scope.Deployment, RootRevision: s.Object(AppsKey).Revision, InventoryRevision: revision, Plan: plan.Digest(), Changes: changes, SecretEnvRequiresNewGeneration: plan.SecretEnvironmentServices(), Replacement: replacement, IgnoredAutomationRoutes: plan.AutomationPathRoutes(), WaitingHosts: waiting, IngressSlots: slots, ExitChecksWithoutProbes: plan.ExitChecksWithoutProbes(), MissingWaitTargets: apps.missingWaitTargets(tenant, plan.Scope().App, plan)})
		if err != nil {
			return nil, err
		}
	}
	if len(raw) == 0 || len(raw) > deployment.ArtifactMaxBytes {
		return nil, ErrCatalog
	}
	digest := sha256.Sum256(raw)
	if r.Digest != ([32]byte{}) && r.Digest != digest {
		return nil, access.ErrConflict
	}
	return raw, nil
}

// planHasAddresses reports a Task of the plan attached to a network with a
// book address: a takeover of it needs a third address.
func planHasAddresses(plan deployment.Blueprint) bool {
	for _, step := range plan.Steps() {
		var service struct {
			Networks map[string]struct{ IPv4, IPv6 string }
		}
		if step.Kind != "task" || json.Unmarshal(step.Goal, &service) != nil {
			continue
		}
		for _, attachment := range service.Networks {
			if attachment.IPv4 != "" || attachment.IPv6 != "" {
				return true
			}
		}
	}
	return false
}

// noteRouteRequests adds to the change of each listener the `requests` its
// lines hold it to.
func noteRouteRequests(changes []deployment.Change, plan deployment.Blueprint) {
	for _, step := range plan.Steps() {
		var d deployment.IngressDeclaration
		if step.Kind != "ingress" || json.Unmarshal(step.Goal, &d) != nil {
			continue
		}
		var lines []string
		for _, r := range d.Routes {
			if r.Limits != nil && r.Limits.RequestsWritten {
				lines = append(lines, fmt.Sprintf("%s%s %d", r.Host, r.Path, r.Limits.Requests))
			}
		}
		if len(lines) == 0 {
			continue
		}
		note := "requests at once, more wait: " + strings.Join(lines, ", ")
		for at := range changes {
			if changes[at].Key != step.Key {
				continue
			}
			if changes[at].Reason != "" {
				note = changes[at].Reason + "; " + note
			}
			changes[at].Reason = note
		}
	}
}
