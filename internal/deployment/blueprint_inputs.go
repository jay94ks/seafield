// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strconv"
	"sync"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/secrets"
)

// Inputs resolves metadata aliases to the same D2 consumer recipe. generation
// comes from the real committed task; it is never assumed to be one by a plan.
// Source existence/ACL/approvals are checked by Required/Bindings.Reserve using
// current trees, including a namespace change if it has actually committed.
func (b Blueprint) Inputs(service, consumer string, generation uint64, requester [32]byte) (Needs, error) {
	n, err := b.inputMetadata(service, requester)
	if err != nil {
		return Needs{}, err
	}
	n.Consumer, n.Generation = consumer, generation
	if !validNeeds(n) {
		return Needs{}, ErrInputs
	}
	return n, nil
}

func (b Blueprint) inputMetadata(service string, requester [32]byte) (Needs, error) {
	s, logical, inputErr := b.taskInput(service)
	if inputErr != nil || b.d.Schema != 1 {
		return Needs{}, ErrInputs
	}
	var owner [32]byte
	for _, step := range b.d.Steps {
		if step.Kind == "task" && step.Key == ResourceKey("task", b.d.Tenant, b.d.App, service) {
			owner = step.Owner
			break
		}
	}
	n := Needs{Use: secrets.Use{Tenant: b.d.Tenant, User: b.d.Actor, App: b.d.App, Deployment: b.d.Deployment, Service: logical, Node: s.Sfc.Node, NodeKey: owner, RequesterKey: requester}}
	n.ResourceKeys = lifecycle.OwnIdentityTransitions(b.d.Nodes[s.Sfc.Node].ResourceKeys)
	n.RegistrySources = slices.Clone(b.d.RegistrySources[logical])
	if s.Sfc.Instance != nil {
		instance := *s.Sfc.Instance
		n.Instance = &instance
	}
	if b.d.Checkers != nil {
		program, err := b.d.Checkers.Task(logical)
		if err != nil {
			return Needs{}, err
		}
		selection, err := program.Selection()
		if err != nil {
			return Needs{}, err
		}
		n.Lifecycle = selection
	}
	n.Sources = selectorSources(b.d.Input, b.d.Tenant, s)
	if len(s.Sfc.Socket) != 0 {
		n.Socket = &SocketNeeds{Generation: 1}
		for _, source := range resolveSelectors(b.d.Input, b.d.Tenant, s.Sfc.Socket) {
			if !slices.Contains(n.Socket.Sources, source) {
				n.Socket.Sources = append(n.Socket.Sources, source)
			}
		}
	}
	for _, mount := range s.Secrets {
		def := b.d.Input.Secrets[mount.Source]
		if len(s.Sfc.Sources) == 0 {
			if def.File == "" && !def.External {
				return Needs{}, inputError("SECRET_SOURCES_REQUIRED", service)
			}
			id := mount.Source
			if def.Name != "" {
				id = def.Name
			}
			source := Source{Realm: b.d.Tenant, Object: id}
			if !slices.Contains(n.Sources, source) {
				n.Sources = append(n.Sources, source)
			}
		}
		uid, _ := strconv.ParseUint(mount.UID, 10, 32)
		gid, _ := strconv.ParseUint(mount.GID, 10, 32)
		mode, _ := strconv.ParseUint(mount.Mode, 8, 32)
		n.Files = append(n.Files, Projection{Key: def.Sfc.Key, Target: mount.Target, UID: uint32(uid), GID: uint32(gid), Mode: uint32(mode)})
	}

	for _, env := range s.Sfc.SecretEnv {
		def := b.d.Input.Secrets[env.Source]
		if len(s.Sfc.Sources) == 0 {
			if def.File == "" && !def.External {
				return Needs{}, inputError("SECRET_SOURCES_REQUIRED", service)
			}
			id := env.Source
			if def.Name != "" {
				id = def.Name
			}
			source := Source{Realm: b.d.Tenant, Object: id}
			if !slices.Contains(n.Sources, source) {
				n.Sources = append(n.Sources, source)
			}
		}
		n.Files = append(n.Files, Projection{Key: def.Sfc.Key, Target: env.Name, Mode: 0400, Kind: "env"})
	}
	for _, mount := range s.Volumes {
		key := b.volumeKey(mount.Source)
		n.Volumes = append(n.Volumes, VolumeNeed{key, !mount.ReadOnly})
		if ref, ok := b.d.FixedVolumes[mount.Source]; ok {
			if n.FixedVolumes == nil {
				n.FixedVolumes = map[string]VolumeReference{}
			}
			n.FixedVolumes[key] = ref
		}
	}
	if !validInputMetadata(n) {
		return Needs{}, ErrInputs
	}
	return n, nil
}

// selectorSources resolves a service's `secrets_from` selectors to Vault
// objects: tenant realm by default, the cluster realm for cluster/NAME, and
// app-local Vault aliases to their object IDs.
func selectorSources(c Compose, tenant string, s ComposeService) []Source {
	return resolveSelectors(c, tenant, s.Sfc.Sources)
}

func resolveSelectors(c Compose, tenant string, selectors []Selector) []Source {
	var out []Source
	for _, selector := range selectors {
		realm := tenant
		id := selector.Secret
		if selector.Group != "" {
			id = selector.Group
		}
		if selector.Scope == SecretScopeCluster {
			realm = ""
		} else if selector.Scope == SecretScopeApp {
			// pinned to the app-scope object's ID in the tenant tree
		} else if v := c.Sfc.Vault; v != nil {
			if selector.Secret != "" {
				if o, ok := v.Tree.Secrets[id]; ok {
					id = o.ID
				}
			} else {
				if o, ok := v.Tree.Groups[id]; ok {
					id = o.ID
				}
			}
		}
		out = append(out, Source{Realm: realm, Object: id})
	}
	return out
}

// secretInputSources is every Vault object a service's inputs read: its
// selectors, or without them the names of its mounted and env secrets (the
// same rule as inputMetadata).
func secretInputSources(c Compose, tenant string, s ComposeService) []Source {
	out := selectorSources(c, tenant, s)
	if len(s.Sfc.Sources) != 0 {
		return out
	}
	add := func(name string) {
		def := c.Secrets[name]
		if def.File == "" && !def.External {
			return
		}
		id := name
		if def.Name != "" {
			id = def.Name
		}
		if source := (Source{Realm: tenant, Object: id}); !slices.Contains(out, source) {
			out = append(out, source)
		}
	}
	for _, mount := range s.Secrets {
		add(mount.Source)
	}
	for _, env := range s.Sfc.SecretEnv {
		add(env.Source)
	}
	return out
}

// InputMetadata is an owned permission/selection recipe for planning. It has
// no consumer or generation and is not a reservation, permit, or native fact.
func (b Blueprint) InputMetadata(taskID string, requester [32]byte) (Needs, error) {
	n, err := b.inputMetadata(taskID, requester)
	return ownNeeds(n), err
}

// ApprovalUses shares the exact metadata resolution used by real Inputs. It
// needs no consumer lease or invented task generation before commit.
func (b Blueprint) ApprovalUses(requester [32]byte) (map[string][]secrets.Use, error) {
	uses := map[string][]secrets.Use{}
	for _, step := range b.Steps() {
		if step.Kind != "task" {
			continue
		}
		service, err := ResourceIDFromKey("task", b.d.Tenant, b.d.App, step.Key)
		if err != nil {
			return nil, err
		}
		n, err := b.inputMetadata(service, requester)
		if err != nil {
			return nil, err
		}
		add := func(realm string, use secrets.Use) {
			// The password approval covers a logical service on a node, not
			// a fabricated extra identity per ordinal. Every actual Binding
			// still reserves its own consumer/generation and usage capacity.
			if !slices.ContainsFunc(uses[realm], func(previous secrets.Use) bool { return useEqual(previous, use) }) {
				uses[realm] = append(uses[realm], use)
			}
		}
		for realm, use := range approvalRealmUses(n) {
			add(realm, use)
		}
		socket, ok, err := b.socketMetadata(service, requester)
		if err != nil {
			return nil, err
		}
		if ok {
			for realm, use := range realmUses(socket) {
				add(realm, use)
			}
		}
	}
	return uses, nil
}

func (e Execution) Blueprint() Blueprint {
	raw, _ := json.Marshal(e.d.Plan)
	return decodeBlueprintOnce(raw)
}

// blueprintMemo keeps the blueprints decoded from stored plans, by the digest
// of the stored bytes. Decoding re-parses and re-validates the whole compose
// document, which every report of an app's step used to pay again; the same
// bytes always decode to the same value, and a refused form is never kept.
//
// It is a least-recently-used cache of blueprintMemoLimit entries: a
// hsim-compute plan is about 55 KB encoded and roughly 250 KB decoded, so the
// bound is about 8 MB however many revisions pass. Blueprint is immutable: every
// accessor returns copies of what it holds, so a cached value cannot be changed
// by a caller and every node applies the same plan to the same result.
var blueprintMemo = newBlueprintLRU(blueprintMemoLimit)

const blueprintMemoLimit = 32

type blueprintLRU struct {
	sync.Mutex
	limit int
	order *list.List // front = most recently used; values are *blueprintMemoEntry
	byKey map[[32]byte]*list.Element
}

type blueprintMemoEntry struct {
	key [32]byte
	b   Blueprint
}

func newBlueprintLRU(limit int) *blueprintLRU {
	return &blueprintLRU{limit: limit, order: list.New(), byKey: map[[32]byte]*list.Element{}}
}

func (c *blueprintLRU) get(key [32]byte) (Blueprint, bool) {
	c.Lock()
	defer c.Unlock()
	el, ok := c.byKey[key]
	if !ok {
		return Blueprint{}, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*blueprintMemoEntry).b, true
}

func (c *blueprintLRU) put(key [32]byte, b Blueprint) {
	c.Lock()
	defer c.Unlock()
	if el, ok := c.byKey[key]; ok {
		c.order.MoveToFront(el)
		return
	}
	c.byKey[key] = c.order.PushFront(&blueprintMemoEntry{key, b})
	for c.order.Len() > c.limit {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.byKey, last.Value.(*blueprintMemoEntry).key)
	}
}

func (c *blueprintLRU) len() int {
	c.Lock()
	defer c.Unlock()
	return c.order.Len()
}

func decodeBlueprintOnce(raw []byte) Blueprint {
	key := sha256.Sum256(raw)
	if b, ok := blueprintMemo.get(key); ok {
		return b
	}
	b, err := DecodeBlueprint(raw)
	if err != nil {
		return b
	}
	blueprintMemo.put(key, b)
	return b
}

// DecodeBlueprint restores bounded canonical metadata only. Runtime policy,
// availability and per-resource CAS still require current revalidation. It
// never converts a stored plan into a health or command-commit receipt.
func DecodeBlueprint(raw []byte) (Blueprint, error) {
	if len(raw) > 4<<20 {
		return Blueprint{}, refuseInputs("decode size")
	}
	var d blueprintRecord
	if json.Unmarshal(raw, &d) != nil || d.Schema != 1 || d.Cluster == ([32]byte{}) || !identifier(d.Actor) || !identifier(d.Tenant) || !identifier(d.App) || !identifier(d.Deployment) || d.Input.Name != d.App || d.Input.Sfc.Tenant != d.Tenant || d.Input.Sfc.Deployment != d.Deployment || d.Input.validate() != nil || len(d.Steps) == 0 && !d.Input.allowEmpty() || len(d.Steps) > 1024 {
		return Blueprint{}, refuseInputs("decode header")
	}
	if d.Input.Standalone != (d.InputKind == ProgressiveInputKind) {
		return Blueprint{}, refuseInputs("decode standalone-kind")
	}
	if d.InputKind != "" && d.InputKind != "app" && d.InputKind != ProgressiveInputKind || (d.InputKind == "app" || d.InputKind == ProgressiveInputKind) && d.Input.validateApp(d.InputKind == ProgressiveInputKind) != nil {
		return Blueprint{}, refuseInputs("decode input-kind")
	}
	if d.DefaultNode != "" && (!identifier(d.DefaultNode) || d.InputKind != "app" || d.Input.Sfc.Delivery == nil || !d.Input.Sfc.Delivery.Enabled) {
		return Blueprint{}, refuseInputs("decode default-node")
	}
	if !validCheckerPlan(d) {
		return Blueprint{}, refuseInputs("decode checker-plan")
	}
	if !validPlanTaskMetadata(d) {
		return Blueprint{}, refuseInputs("decode task-metadata")
	}
	if !validBlueprintDocument(Blueprint{d}) {
		return Blueprint{}, refuseInputs("decode original-document")
	}
	steps := map[string]Step{}
	for _, s := range d.Steps {
		prefix := ResourceKey(s.Kind, d.Tenant, d.App, "root")
		if prefix == "" || len(s.Key) < len(prefix)-4 || s.Completion != Committed && s.Completion != Applied && s.Completion != Healthy && s.Completion != Completed && s.Completion != Released {
			return Blueprint{}, refuseInputs("decode step-completion")
		}
		id := s.Key[len(prefix)-4:]
		if ResourceKey(s.Kind, d.Tenant, d.App, id) != s.Key || !json.Valid(s.Goal) || s.Retain != (s.Kind == "volume" || s.Kind == "namespace") {
			return Blueprint{}, refuseInputs("decode step-key")
		}
		if s.Node != "" {
			n, ok := d.Nodes[s.Node]
			if !ok || !n.resourceIdentity(d.Cluster, s.Node, s.Owner) || (s.Kind == "task" || s.Kind == "inputs") && n.Key != s.Owner || n.Generation == 0 || n.Revision == 0 {
				return Blueprint{}, refuseInputs("decode step-node")
			}
		} else if s.Owner != ([32]byte{}) || s.Kind != "namespace" && s.Kind != "delivery" && s.Kind != "route" {
			return Blueprint{}, refuseInputs("decode step-owner")
		}
		if s.Base.Key != s.Key || s.Base.Generation > s.Base.Revision || s.BasePresent && (s.Base.Revision == 0 || s.Base.Generation == 0) {
			return Blueprint{}, refuseInputs("decode step-base")
		}
		if _, exists := steps[s.Key]; exists {
			return Blueprint{}, refuseInputs("decode step-duplicate")
		}
		steps[s.Key] = s
	}
	ordered, e := orderSteps(steps)
	if e != nil {
		return Blueprint{}, stageInputs(e, "decode step-graph")
	}
	if e = validateLifetimes(ordered); e != nil {
		return Blueprint{}, stageInputs(e, "decode step-lifetimes")
	}
	if !validStableReferences(ordered, d.RunOnceEdges) {
		return Blueprint{}, refuseInputs("decode stable-references")
	}
	if !slices.IsSorted(d.Replaced) || len(slices.Compact(slices.Clone(d.Replaced))) != len(d.Replaced) || slices.ContainsFunc(d.Replaced, func(key string) bool { s, ok := steps[key]; return !ok || s.Kind != "task" }) {
		return Blueprint{}, refuseInputs("decode replaced")
	}
	a, _ := json.Marshal(ordered)
	actual, _ := json.Marshal(d.Steps)
	if !bytes.Equal(a, actual) {
		return Blueprint{}, refuseInputs("decode step-order")
	}
	b := Blueprint{d}
	// All representation/graph/frozen metadata checks ran above. Encoding
	// here is solely the canonical byte comparison, not another validation.
	canonical, _ := json.Marshal(d)
	if !bytes.Equal(raw, canonical) {
		return Blueprint{}, refuseInputs("decode canonical-bytes")
	}
	return b, nil
}

// ValidateCurrent is mandatory before accepting an untrusted/stored plan for a
// new operation. Decode checks representation, not authorization or the graph's
// agreement with a caller-supplied declaration. Accepted operations subsequently
// resume their frozen commands rather than recompiling a different artifact.
func (b Blueprint) ValidateCurrent(policy access.Catalog, ctx PlanningContext) error {
	if ctx.Actor != b.d.Actor || ctx.Cluster != b.d.Cluster || ctx.Tenant != "" && ctx.Tenant != b.d.Tenant || ctx.Project != "" && ctx.Project != b.d.App || ctx.Deployment != "" && ctx.Deployment != b.d.Deployment {
		return inputError("PLAN_SCOPE_CONFLICT", "plan")
	}
	if b.d.Checkers != nil {
		if b.d.Checkers.ValidateCatalog(ctx.Checkers) != nil {
			return ErrInputs
		}
		// Only immutable original inline staging facts are reused. Freeze still
		// checks current policy, provider membership and exact named versions.
		ctx.CheckerSources = b.inlineCheckerSources()
	}
	ctx.Replaced = nil
	if len(b.d.Replaced) != 0 {
		ctx.Replaced = map[string]bool{}
		for _, key := range b.d.Replaced {
			ctx.Replaced[key] = true
		}
	}
	current, e := compile(b.d.Input, policy, ctx, nil, b.d.InputKind)
	if e != nil {
		return e
	}
	current = b.keepOriginal(current)
	if !validBlueprintDocument(current) || current.Digest() != b.Digest() {
		return inputError("PLAN_CONFLICT", "plan")
	}
	return nil
}
