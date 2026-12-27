// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// AdoptAppAction registers an app from an export of an older cluster
// (next-version/adopt-command.md). The registered app is a declaration only: it
// has one accepted document, no claims and no execution, and reads as down
// until a deploy starts it.
const AdoptAppAction = "adopt-app"

// AppAdoptionData is the Data of an "apps" item: the accepted document of the
// app and what was applied over it. DefaultNode is the name of the server the
// app was deployed to when its document names none for a service. Deployment is
// the app's deployment ID; absent when it is the app name.
type AppAdoptionData struct {
	Tenant, App   string
	Deployment    string `json:",omitempty"`
	Down          bool
	Document      string
	Overlays      []deployment.AppFieldOverlay `json:",omitempty"`
	LocalDocument string                       `json:",omitempty"`
	DefaultNode   string                       `json:",omitempty"`
	CD            *AppAdoptedCD                `json:",omitempty"`
	// Images is the digest each service that names a tag ran.
	Images []deployment.AdoptedImage `json:",omitempty"`
}

// AppAdoptedCD is the continuous delivery of an app: what the document of its
// newest version does not say.
type AppAdoptedCD struct {
	Policy    deployment.DeliveryDeclaration
	Paused    bool     `json:",omitempty"`
	Approvers []string `json:",omitempty"` // user IDs
}

// AppAdopt is adopt-app's payload. The item's Data does not fit in one command:
// the payload carries the item without it, and Upload names the importer's
// complete upload of those bytes (app App, deployment App). Operation is the
// operation ID the registration is recorded under.
type AppAdopt struct {
	Tenant, App, Operation, Upload string
	Adoption                       exportbundle.Adoption
}

// AppAdopted is what a registered app keeps of the adoption.
type AppAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	DefaultNode  string        `json:",omitempty"`
	CD           *AppAdoptedCD `json:",omitempty"`
	// Images is AppAdoptionData.Images, used until a deployment succeeds.
	Images []deployment.AdoptedImage `json:",omitempty"`
}

func appAdoptOf(change Change) (AppAdopt, bool) {
	var q AppAdopt
	// A removal (the app is not in a later export) has no data and no upload.
	ok := canonical(change.Payload, &q) == nil && change.Expected == 0 && q.Adoption.Data == nil && q.Adoption.Boxes == nil &&
		q.Tenant != "" && q.App != "" && q.Operation != "" && q.Adoption.OldID == q.Tenant+"/"+q.App
	ok = ok && (q.Upload != "" || q.Adoption.Replaces != "")
	return q, ok
}

// maxAdoptImages bounds the image digests of one app: a Task each.
const maxAdoptImages = 256

// maxAdoptMissing is how many missing references one refusal names.
const maxAdoptMissing = 20

func (p Policy) reduceAppAdopt(s state.State, a Apps, c access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	q, ok := appAdoptOf(op.Change)
	if !ok {
		return nil, state.Invalid
	}
	if q.Adoption.Kind != "apps" {
		return state.RefuseCode(AdoptUnknownKind, "adopt apps: the item is of kind "+q.Adoption.Kind)
	}
	key := appKey(q.Tenant, q.App)
	entry, exists := a.lookup(key)
	if q.Upload == "" {
		return p.removeAdoptedApp(s, a, q, key, entry, exists, op)
	}
	switch {
	case exists && entry.Adopted != nil && entry.Adopted.ExportDigest == q.Adoption.Digest:
		return state.RefuseCode(AdoptAlready, "adopt apps: the app "+key+" is already adopted from this export")
	case exists && q.Adoption.Replaces == "":
		return state.RefuseCode(AdoptExists, "adopt apps: the app "+key+" already exists")
	case exists:
		if why := replaceRefusal(entry, q.Adoption); why != "" {
			return state.RefuseCode(AdoptCheckRefused, "adopt apps: "+key+" "+why)
		}
	case q.Adoption.Replaces != "":
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: "+key+" names an adoption it replaces, but none is recorded")
	}
	virtual, err := p.VirtualApps(s)
	if err != nil {
		p.note("the virtual app book does not read: " + err.Error())
		return nil, state.Invalid
	}
	if _, taken := virtual.Lookup(q.Tenant, q.App); taken {
		return state.RefuseCode(AdoptExists, "adopt apps: a virtual app is named "+key)
	}
	if !exists && a.count() >= maxApps {
		return state.Refuse(fmt.Sprintf("the cluster already has %d apps", maxApps))
	}
	index := slices.IndexFunc(a.uploads, func(u deployment.Upload) bool {
		return u.Tenant == q.Tenant && u.User == op.Change.Principal && u.ID == q.Upload && u.App == q.App
	})
	if index < 0 {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: no upload of that ID holds the item of "+key)
	}
	if a.deliveryUploadHeld(a.uploads[index]) || p.moveUploadHeld(s, a.uploads[index]) {
		return state.Refuse("something else still holds the upload")
	}
	raw, err := a.uploads[index].Complete()
	if err != nil {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the upload of "+key+" is not complete")
	}
	item := q.Adoption
	item.Data = raw
	if refused, code := checkedAdoption(item, "apps"); code != state.Applied {
		return refused, code
	}
	var d AppAdoptionData
	if !strictAdoptData(raw, &d) || d.Tenant != q.Tenant || d.App != q.App {
		return state.RefuseCode(AdoptDigestMismatch, "adopt apps: the item's data is not the app "+key)
	}
	deploymentID := cmp.Or(d.Deployment, d.App)
	if a.uploads[index].Deployment != deploymentID {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the upload of "+key+" names another deployment than the item")
	}
	tenant, ok := c.Tenant(d.Tenant)
	if !ok || !tenant.Enabled {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the tenant "+d.Tenant+" of app "+key+" is not adopted yet or is disabled")
	}
	scope := deployment.AppScope{Cluster: p.Cluster, Tenant: d.Tenant, App: d.App, Deployment: deploymentID}
	var local *deployment.LocalServicesDocument
	if d.LocalDocument != "" {
		local = &deployment.LocalServicesDocument{Revision: 1, Actor: op.Change.Principal, Body: []byte(d.LocalDocument), Digest: sha256.Sum256([]byte(d.LocalDocument))}
	}
	input, err := deployment.RestoreAppInput([]byte(d.Document), local, scope, d.Overlays)
	if err != nil || input.Name != "" && input.Name != d.App {
		p.note(fmt.Sprintf("adopt apps: the document of %s does not read: %v", key, err))
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the stored document of "+key+" does not read in this cluster")
	}
	if d.CD != nil && (!d.CD.Policy.Enabled || !slices.IsSorted(d.CD.Approvers) || len(slices.Compact(slices.Clone(d.CD.Approvers))) != len(d.CD.Approvers)) {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the continuous delivery settings of "+key+" do not read")
	}
	if len(d.Images) > maxAdoptImages || slices.ContainsFunc(d.Images, func(i deployment.AdoptedImage) bool { return !i.Valid() }) {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the image digests of "+key+" do not read")
	}
	missing, err := p.adoptAppMissing(s, d, input)
	if err != nil {
		p.note("adopt apps: " + err.Error())
		return nil, state.Invalid
	}
	if len(missing) != 0 {
		more := ""
		if n := len(missing) - maxAdoptMissing; n > 0 {
			missing, more = missing[:maxAdoptMissing], fmt.Sprintf(" and %d more", n)
		}
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: "+key+" needs, before it can be registered: "+strings.Join(missing, ", ")+more)
	}

	cmd, err := EntryCommand(op)
	if err != nil {
		return nil, state.Invalid
	}
	body := []byte(d.Document)
	plan := sha256.Sum256(body)
	at := uint64(op.At)
	inventory, err := deployment.NewRetiredInventory(p.Cluster, d.Tenant, d.App, deploymentID, deployment.OperationSummary{ID: q.Operation, Plan: plan, CompletedAt: at, Submitter: cmd.Actor, Epoch: cmd.Epoch})
	if err != nil {
		return nil, state.Invalid
	}
	version := appVersion{AppRevisionView: AppRevisionView{Revision: 1, Tenant: d.Tenant, App: d.App, Deployment: deploymentID, Digest: plan, Plan: plan, Length: len(body), SubmittedBy: op.Session.User, Operation: q.Operation, AcceptedAt: at, CompletedAt: at, Source: "upload", Status: "Retired", OriginalRetained: true}, Body: body, Overlays: d.Overlays}
	if len(d.Overlays) != 0 {
		encoded, err := json.Marshal(d.Overlays)
		if err != nil {
			return nil, state.Invalid
		}
		version.OverlayLength, version.OverlayDigest = len(encoded), sha256.Sum256(encoded)
	}
	if local != nil {
		version.LocalBody, version.LocalRevision, version.LocalActor = local.Body, local.Revision, local.Actor
		version.LocalDigest, version.LocalLength = local.Digest, len(local.Body)
	}
	origin := op
	entry = appEntry{Inventory: inventory, Origin: origin, Down: &origin, LastVersion: 1, Versions: []appVersion{version},
		Adopted: &AppAdopted{ExportDigest: item.Digest, OldID: item.OldID, OldRevision: item.OldRevision, DefaultNode: d.DefaultNode, CD: d.CD, Images: d.Images}}
	if why := appVersionsRefusal(entry); why != "" {
		p.note("adopt apps: " + key + ": " + why)
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: the stored document of "+key+" does not fit this cluster's app records")
	}
	a.setIntent(key, entry, op)
	a.uploads = slices.Delete(slices.Clone(a.uploads), index, index+1)
	return p.appsCheckpoint(s, a, uint64(op.At))
}

// replaceRefusal says why a later export of the app cannot take the place of
// the recorded registration, or "". Only a registration nothing has touched is
// replaced: the app never ran here, so no container is involved.
func replaceRefusal(entry appEntry, item exportbundle.Adoption) string {
	switch {
	case entry.Adopted == nil:
		return "was not registered from an export"
	case item.Replaces != entry.Adopted.ExportDigest:
		return "does not replace the adoption recorded for it"
	case len(item.Data) != 0 && item.OldRevision < entry.Adopted.OldRevision:
		return "is older than the adoption recorded for it"
	}
	_, running := entry.Inventory.Execution()
	if running || len(entry.Inventory.Claims()) != 0 || entry.Delivery != nil || entry.PendingSync != nil || entry.Op == nil ||
		entry.Origin.Change.Action != AdoptAppAction || entry.Op.ID != OpID(entry.Origin.Session.User, entry.Origin.RequestID) {
		return "was changed in this cluster since it was adopted"
	}
	return ""
}

// removeAdoptedApp takes an app back that a later export no longer has.
func (p Policy) removeAdoptedApp(s state.State, a Apps, q AppAdopt, key string, entry appEntry, exists bool, op UserOperation) (map[string][]byte, state.Code) {
	if refused, code := checkedAdoption(q.Adoption, "apps"); code != state.Applied {
		return refused, code
	}
	if !exists {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: "+key+" was not adopted from an export, so there is nothing to take back")
	}
	if why := replaceRefusal(entry, q.Adoption); why != "" {
		return state.RefuseCode(AdoptCheckRefused, "adopt apps: "+key+" "+why)
	}
	entries := make(map[string]appEntry, a.count())
	for k, old := range a.each() {
		if k != key {
			entries[k] = old
		}
	}
	a.setEntries(entries)
	return p.appsCheckpoint(s, a, uint64(op.At))
}

// adoptAppMissing names what the app's declaration refers to by name and this
// cluster does not have yet. Registration claims nothing, so only existence and
// the fixed attributes of volumes are checked; domains are not (the importer
// lists the unregistered hosts).
func (p Policy) adoptAppMissing(s state.State, d AppAdoptionData, input deployment.Compose) ([]string, error) {
	missing := map[string]bool{}
	members, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	joined := []string{}
	for _, e := range members.Entries {
		if !membership.FullMember(e) || members.Gone(e.Peer.ID) {
			continue
		}
		joined = append(joined, e.Peer.ID)
		if e.Peer.Name != "" {
			names[string(e.Peer.Name)] = e.Peer.ID
		}
	}
	// node is the ID of a server reference, or "" when no server has it.
	node := func(ref string) string {
		if id, ok := names[ref]; ok {
			return id
		}
		if slices.Contains(joined, ref) {
			return ref
		}
		if ref != "" {
			missing["node "+ref] = true
		}
		return ""
	}
	node(d.DefaultNode)
	if d.CD != nil {
		catalog, err := p.Catalog(s)
		if err != nil {
			return nil, err
		}
		for _, id := range d.CD.Approvers {
			// A disabled approver stays one; approving refuses them.
			if _, ok := catalog.User(id); !ok {
				missing["approver user "+id] = true
			}
		}
	}
	registry, err := p.Volumes(s)
	if err != nil {
		return nil, err
	}
	resources, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	vault, err := p.Vault(s)
	if err != nil {
		return nil, err
	}
	resolve := secretResolver(vault.Trees, d.Tenant)
	serviceNodes := func(service deployment.ComposeService) []string {
		refs := service.Sfc.Nodes
		if len(refs) == 0 {
			refs = []string{service.Sfc.Node}
			if service.Sfc.Node == "" {
				refs = []string{d.DefaultNode}
			}
		}
		out := []string{}
		for _, ref := range refs {
			if id := node(ref); id != "" {
				out = append(out, id)
			}
		}
		return out
	}
	used := map[string][]string{} // network alias -> server IDs
	for _, service := range input.Services {
		on := serviceNodes(service)
		for alias := range service.Networks {
			used[alias] = append(used[alias], on...)
		}
		for _, selector := range append(slices.Clone(service.Sfc.Sources), service.Sfc.Socket...) {
			if _, code, _ := resolve(d.App, selector); code != "" {
				missing["secret "+selector.String()] = true
			}
		}
	}
	for alias, v := range input.Volumes {
		scope := volumes.Scope{Tenant: d.Tenant, App: d.App, ID: alias}
		if v.External {
			scope.App = ""
			if v.Name != "" {
				scope.ID = v.Name
			}
		}
		declared := node(v.Sfc.Node)
		entry, ok := registry.entries[scope.Key()]
		if _, pending := registry.creations[creationKey(scope)]; !ok && pending {
			missing["volume "+scope.ID+" (not ready yet)"] = true
			continue
		}
		if !ok || entry.State.DeleteRevision() != 0 {
			missing["volume "+scope.ID+" (not registered)"] = true
			continue
		}
		if v.External {
			continue
		}
		owner, _ := entry.State.Owner()
		spec := entry.Native.Spec
		mode, modeErr := strconv.ParseUint(v.Sfc.Mode, 8, 32)
		switch {
		case declared != "" && owner.Node != declared:
			missing["volume "+alias+" (on another server than the document says)"] = true
		case v.Sfc.UID != 0 && spec.UID != v.Sfc.UID || v.Sfc.GID != 0 && spec.GID != v.Sfc.GID || v.Sfc.Mode != "" && (modeErr != nil || uint64(spec.Mode) != mode):
			missing["volume "+alias+" (other owner or mode than the document says)"] = true
		case entry.CapacityBytes != 0 && entry.CapacityBytes < uint64(v.Sfc.Capacity):
			missing["volume "+alias+" (smaller than the document says)"] = true
		}
	}
	for alias, network := range input.Networks {
		if !network.External {
			continue
		}
		name := network.Name
		if name == "" {
			name = alias
		}
		on := used[alias]
		found := false
		if len(on) == 0 {
			on = joined
			for _, id := range on {
				if _, ok := resources.Networks.NamedNetwork(d.Tenant, name, id); ok {
					found = true
					break
				}
			}
		} else {
			found = true
			for _, id := range on {
				if _, ok := resources.Networks.NamedNetwork(d.Tenant, name, id); !ok {
					found = false
				}
			}
		}
		if !found {
			missing["network "+name] = true
		}
	}
	if in := input.Sfc.Ingress; in != nil {
		node(in.Node)
		for _, route := range in.Routes {
			node(route.Node)
		}
	}
	for _, r := range input.Sfc.Registries {
		node(r.Node)
	}
	out := make([]string, 0, len(missing))
	for text := range missing {
		out = append(out, text)
	}
	slices.Sort(out)
	return out, nil
}

// AdoptedApps lists the apps registered from an export, by old ID.
func (p Policy) AdoptedApps(s state.State) (map[string]AdoptedItem, error) {
	a, err := p.readOnlyApps(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for key, entry := range a.each() {
		if entry.Adopted != nil {
			out[entry.Adopted.OldID] = AdoptedItem{Digest: entry.Adopted.ExportDigest, NewID: key}
		}
	}
	return out, nil
}
