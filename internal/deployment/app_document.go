// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
)

// AppDocument binds original user bytes to the same effective plan. Overrides
// are explicit CD field overlays, never fetched Secret values or permissions.
type AppDocument struct {
	StandaloneScope string                 `json:"ProgressiveScope,omitempty"`
	StandaloneMode  string                 `json:"ProgressiveMode,omitempty"`
	StandaloneName  string                 `json:"ProgressiveName,omitempty"`
	LocalServices   *LocalServicesDocument `json:",omitempty"`
	Body            []byte
	DefaultNode     string             `json:",omitempty"`
	Overrides       []DeliveryOverride `json:",omitempty"`
	Imported        *ImportedLayers    `json:",omitempty"`
}

// AppFieldOverlay retains public accepted values. It is deliberately distinct
// from DeliveryOverride's current permission/owner anchors; reads grant no edit.
type AppFieldOverlay struct {
	Path     []string
	Value    json.RawMessage
	Revision uint64
	Actor    string
}

// ImportedLayers is what an imported app kept over its file without continuous
// delivery. Bringing that app up from down carries it while its newest version
// keeps it.
type ImportedLayers struct {
	Local    []byte            `json:",omitempty"` // added services file
	Overlays []AppFieldOverlay `json:",omitempty"`
}

func ownImported(l *ImportedLayers) *ImportedLayers {
	if l == nil {
		return nil
	}
	n := ImportedLayers{Local: bytes.Clone(l.Local)}
	for _, o := range l.Overlays {
		n.Overlays = append(n.Overlays, AppFieldOverlay{Path: slices.Clone(o.Path), Value: bytes.Clone(o.Value), Revision: o.Revision, Actor: o.Actor})
	}
	return &n
}

func (l *ImportedLayers) local() *LocalServicesDocument {
	if len(l.Local) == 0 {
		return nil
	}
	// Revision and actor only satisfy the services file check: these services
	// are part of the deployment itself and have no grant of their own.
	return &LocalServicesDocument{Revision: 1, Actor: "imported", Digest: sha256.Sum256(l.Local), Body: l.Local}
}

func RestoreAppInput(raw []byte, local *LocalServicesDocument, scope AppScope, overlays []AppFieldOverlay) (Compose, error) {
	input, err := ParseApp(raw)
	if err != nil {
		return Compose{}, err
	}
	input, err = mergeLocalServices(input, local, scope)
	if err != nil {
		return Compose{}, err
	}
	return applyAppFieldOverlays(input, overlays)
}

// EffectiveInput restores the accepted declaration and its own overlays only.
// It performs no current-policy admission, default-node guessing or I/O; both
// compilation and retained-version image protection use this same operation.
func (d AppDocument) EffectiveInput(scope AppScope) (Compose, error) {
	parse := ParseApp
	if d.StandaloneName != "" {
		parse = ParseStandalone
	}
	input, err := parse(d.Body)
	if err != nil {
		return Compose{}, err
	}
	if d.StandaloneName != "" {
		if scope.App != d.StandaloneScope || !identifier(d.StandaloneScope) || (d.StandaloneMode != "entrypoint" && d.StandaloneMode != "shell") || d.LocalServices != nil || len(d.Overrides) != 0 || validateStandaloneInput(input, d.StandaloneName) != nil {
			return Compose{}, ErrInputs
		}
		applyStandaloneMode(&input, d.StandaloneMode)
		input.Name = scope.App
	}
	local, layers := d.LocalServices, []AppFieldOverlay(nil)
	if l := d.Imported; l != nil {
		// Added services kept with the import stand alone; kept fields may
		// sit beside the field overrides of continuous delivery.
		if d.StandaloneName != "" || len(l.Local) == 0 && len(l.Overlays) == 0 || len(l.Local) != 0 && (d.LocalServices != nil || len(d.Overrides) != 0) {
			return Compose{}, ErrInputs
		}
		if len(l.Local) != 0 {
			local = l.local()
		}
		layers = l.Overlays
	}
	input, err = mergeLocalServices(input, local, scope)
	if err != nil {
		return Compose{}, err
	}
	return applyFieldLayers(input, d.Overrides, layers)
}

// CompileAppDocument retains the exact input, including comments and whitespace.
// The existing compiler still owns normalization, authorization and all goals.
func CompileAppDocument(raw []byte, policy access.Catalog, ctx PlanningContext) (Blueprint, error) {
	return compileAppDocument(raw, nil, nil, policy, ctx, nil)
}

// CompileImportedServicesDocument compiles an imported app's stored document
// with added services that a delivery keeps under their own grant, and the
// fields kept beside them.
func CompileImportedServicesDocument(raw []byte, local LocalServicesDocument, overlays []AppFieldOverlay, policy access.Catalog, ctx PlanningContext) (Blueprint, error) {
	if len(overlays) == 0 {
		return compileAppDocument(raw, nil, nil, policy, ctx, nil, &local)
	}
	return compileAppDocument(raw, nil, overlays, policy, ctx, nil, &local)
}

// CompileImportedAppDocument compiles an imported app's stored document with
// the layers kept over it.
func CompileImportedAppDocument(raw []byte, layers ImportedLayers, policy access.Catalog, ctx PlanningContext) (Blueprint, error) {
	d := AppDocument{Body: raw, Imported: ownImported(&layers)}
	input, err := d.EffectiveInput(AppScope{Tenant: ctx.Tenant, App: ctx.Project, Deployment: ctx.Deployment})
	if err != nil {
		return Blueprint{}, err
	}
	b, err := CompileApp(input, policy, ctx)
	if err != nil {
		return Blueprint{}, err
	}
	d.Body, d.DefaultNode = bytes.Clone(raw), ctx.DefaultNode
	b.d.Document = &d
	if _, err := b.Encode(); err != nil {
		return Blueprint{}, err
	}
	return b, nil
}

func compileAppDocument(raw []byte, overrides []DeliveryOverride, imported []AppFieldOverlay, policy access.Catalog, ctx PlanningContext, move *VolumeMovePlacement, local ...*LocalServicesDocument) (Blueprint, error) {
	if len(local) > 1 {
		return Blueprint{}, ErrInputs
	}
	var additions *LocalServicesDocument
	if len(local) == 1 {
		additions = local[0]
	}
	var layers *ImportedLayers
	if len(imported) != 0 {
		layers = &ImportedLayers{Overlays: imported}
	}
	input, err := (AppDocument{Body: raw, Overrides: overrides, LocalServices: additions, Imported: layers}).EffectiveInput(AppScope{Tenant: ctx.Tenant, App: ctx.Project, Deployment: ctx.Deployment})
	if err != nil {
		return Blueprint{}, err
	}
	var b Blueprint
	if move == nil {
		b, err = CompileApp(input, policy, ctx)
	} else {
		b, err = CompileAppVolumeMove(input, policy, ctx, *move)
	}
	if err != nil {
		return Blueprint{}, err
	}
	b.d.Document = &AppDocument{Body: bytes.Clone(raw), DefaultNode: ctx.DefaultNode, Overrides: ownDeliveryOverrides(overrides), LocalServices: ownLocalServices(additions), Imported: ownImported(layers)}
	if _, err := b.Encode(); err != nil {
		return Blueprint{}, err
	}
	return b, nil
}

// OriginalDocument owns every returned byte. Nil means original bytes were
// never retained, not permission to reconstruct a different YAML as original.
func (b Blueprint) OriginalDocument() *AppDocument {
	if b.d.Document == nil {
		return nil
	}
	d := *b.d.Document
	d.Body, d.Overrides = bytes.Clone(d.Body), ownDeliveryOverrides(d.Overrides)
	d.LocalServices, d.Imported = ownLocalServices(d.LocalServices), ownImported(d.Imported)
	return &d
}

// Only the committed Delivery core may attach historical field-owner/local overlays.
// An ordinary user upload must supply its own original app declaration.
func (b Blueprint) HasDocumentOverrides() bool {
	return b.d.Document != nil && (len(b.d.Document.Overrides) != 0 || b.d.Document.LocalServices != nil || b.d.Document.Imported != nil)
}

func validBlueprintDocument(b Blueprint) bool {
	d := b.d.Document
	if !validFrozenNodeNames(b.d.NodeNames) {
		return false
	}
	if d == nil {
		return true // immutable schema1 artifacts accepted before retention
	}
	if (b.d.InputKind != "app" || d.StandaloneName != "") && (b.d.InputKind != ProgressiveInputKind || d.StandaloneName == "") || len(d.Body) == 0 || len(d.Body) > ArtifactMaxBytes || d.DefaultNode != "" && !identifier(d.DefaultNode) || !validOverrideSet(d.Overrides, ^uint64(0)) || checkOverrideOwners(b, d.Overrides) != nil {
		return false
	}
	input, err := d.EffectiveInput(b.Scope())
	return err == nil && matchesBlueprintInput(input, b, &d.DefaultNode)
}

// This is the existing pure Delivery checkpoint model comparison. It validates
// only the compiler's frozen default resolutions; current authority and goal
// correctness remain with ValidateCurrent and the ordinary compiler.
func matchesBlueprintInput(input Compose, b Blueprint, defaultNode *string) bool {
	// The document names servers; the plan froze the ids it read for them.
	input = input.resolveNodes(b.d.NodeNames)
	// Compile fills explicit CLI scope into an otherwise valid source.
	if input.Name == "" {
		input.Name = b.d.App
	}
	if input.Sfc.Tenant == "" {
		input.Sfc.Tenant = b.d.Tenant
	}
	if input.Sfc.Deployment == "" {
		input.Sfc.Deployment = b.d.Deployment
	}
	// Compile resolves omitted placement/resource defaults from the captured
	// node admission. Check these permitted resolutions without replaying any
	// current catalog, external fetch or side effect during snapshot restore.
	for name, source := range input.Services {
		bound, ok := b.d.Input.Services[name]
		if !ok {
			return false
		}
		// Compile pins unscoped secret selectors to where it found them.
		var pinned bool
		if source.Sfc.Sources, pinned = pinnedSelectors(source.Sfc.Sources, bound.Sfc.Sources, b.d.App); !pinned {
			return false
		}
		if source.Sfc.Socket, pinned = pinnedSelectors(source.Sfc.Socket, bound.Sfc.Socket, b.d.App); !pinned {
			return false
		}
		input.Services[name] = source
		if len(source.Sfc.Nodes) > 0 {
			// Per-instance defaults/addresses live in the frozen Task goals.
			// The original logical service remains the same declaration.
			input.Services[name] = source
			continue
		}
		if source.Sfc.Node == "" {
			source.Sfc.Node = bound.Sfc.Node
			if defaultNode != nil {
				source.Sfc.Node = *defaultNode
			}
		}
		if _, ok := b.d.Nodes[bound.Sfc.Node]; !ok {
			return false
		}
		cpu, err := nanoCPU(source.CPUs)
		if err != nil {
			return false
		}
		actualCPU, err := nanoCPU(bound.CPUs)
		if err != nil || cpu != actualCPU {
			return false
		}
		memory, err := byteSize(source.Memory)
		if err != nil {
			return false
		}
		actualMemory, err := byteSize(bound.Memory)
		if err != nil || memory != actualMemory {
			return false
		}
		reservation, err := byteSize(source.MemoryReservation)
		if err != nil {
			return false
		}
		actualReservation, err := byteSize(bound.MemoryReservation)
		if err != nil || reservation != actualReservation {
			return false
		}
		source.CPUs, source.Memory, source.MemoryReservation = bound.CPUs, bound.Memory, bound.MemoryReservation
		input.Services[name] = source
	}
	for name, source := range input.Volumes {
		if source.Sfc.Node == "" {
			source.Sfc.Node = b.d.Input.Volumes[name].Sfc.Node
		}
		input.Volumes[name] = source
	}
	return bytes.Equal(goal(input), goal(b.d.Input))
}

func CompileAppDocumentVolumeMove(raw []byte, policy access.Catalog, ctx PlanningContext, move VolumeMovePlacement) (Blueprint, error) {
	return compileAppDocument(raw, nil, nil, policy, ctx, &move)
}

// PlanMovedDocument is PlanMoved with an exact original user document. It uses
// the same policy/override/move compiler and retains no native authorization.
func (d Delivery) PlanMovedDocument(raw []byte, policy access.Catalog, ctx PlanningContext, move VolumeMovePlacement) (Blueprint, error) {
	input, err := ParseApp(raw)
	if err != nil || !d.scope(policy, ctx) || d.d.Paused || !d.overrideIdle() || !d.movePolicy(input) {
		return Blueprint{}, ErrInputs
	}
	return compileAppDocument(raw, d.d.Overrides, d.d.Imported, policy, ctx, &move, d.d.LocalServices)
}
