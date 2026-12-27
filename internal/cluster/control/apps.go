// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/eventlog"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

const AppsKey = "control/apps"
const maxApps = 64
const maxAppUploads = 32
const maxAppCheckpoint = 16 << 20

type AppUploadBegin struct {
	Tenant, App, Deployment, ID string
	Length                      int
	Digest                      [32]byte
}
type AppUploadPart struct {
	Tenant, ID string
	Index      int
	Data       []byte
}
type AppUploadSelection struct {
	Tenant, ID string
	User       string `json:",omitempty"`
}
type AppBegin struct {
	Standalone                                 *StandaloneDefinition `json:",omitempty"`
	Target                                     *[32]byte             `json:",omitempty"`
	Tenant, App, Deployment, Upload, Operation string
	Prune                                      bool
	DefaultNode                                string `json:",omitempty"`
	// DisableCD confirms that deploying a file without x-sfc.cd turns the
	// app's CD off (the person said yes, or gave --force).
	DisableCD bool `json:",omitempty"`
	// Local is set only for the added services of an imported app.
	Local *AppBeginLocal `json:",omitempty"`
}
type AppDown struct {
	Tenant, App, Operation string
	Target                 *[32]byte `json:",omitempty"`
}

func appDownTarget(origin UserOperation) [32]byte {
	return sha256.Sum256(append([]byte("sfc-app-down-target-1\x00"), OperationBytes(origin)...))
}

type appEntry struct {
	// Standalone is the progressive app marker and its lifetime metadata
	// (stored as "Progressive"): the app record behind a standalone container.
	Standalone    *StandaloneMetadata  `json:"Progressive,omitempty"`
	Local         *AppLocalGrant       `json:",omitempty"`
	LocalEdit     *UserOperation       `json:",omitempty"`
	CDHistory     []AppCDHistoryRecord `json:",omitempty"`
	CDHistoryNext uint64               `json:",omitempty"`
	CDDecision    *AppCDDecision       `json:",omitempty"`
	TaskRestarts  []TaskRestartRecord  `json:",omitempty"`
	LastVersion   uint64               `json:",omitempty"`
	Versions      []appVersion         `json:",omitempty"`
	Inventory     deployment.Inventory
	Origin        UserOperation
	Down          *UserOperation               `json:",omitempty"`
	Op            *OpMark                      `json:",omitempty"`
	Compacted     *deployment.OperationSummary `json:",omitempty"`
	// Adopted says the app was registered from an export (adopt-app).
	Adopted           *AppAdopted `json:",omitempty"`
	Delivery          *deployment.Delivery
	DeliveryInput     *AppDeliveryInput
	Sync, PendingSync *AppDeliverySync
	// views caches read-only derived views (app_entry_views.go).
	views *appEntryViews `json:"-"`
}
type appRow struct {
	Standalone    *StandaloneMetadata  `json:"Progressive,omitempty"`
	Local         *AppLocalGrant       `json:",omitempty"`
	LocalEdit     *UserOperation       `json:",omitempty"`
	CDHistory     []AppCDHistoryRecord `json:",omitempty"`
	CDHistoryNext uint64               `json:",omitempty"`
	CDDecision    *AppCDDecision       `json:",omitempty"`
	TaskRestarts  []TaskRestartRecord  `json:",omitempty"`
	LastVersion   uint64               `json:",omitempty"`
	Versions      []appVersion         `json:",omitempty"`
	Inventory     json.RawMessage      `json:",omitempty"`
	Origin        UserOperation
	Down          *UserOperation               `json:",omitempty"`
	Op            *OpMark                      `json:",omitempty"`
	Compacted     *deployment.OperationSummary `json:",omitempty"`
	Adopted       *AppAdopted                  `json:",omitempty"`
	Delivery      json.RawMessage              `json:",omitempty"`
	DeliveryInput *AppDeliveryInput            `json:",omitempty"`
	Sync          *AppDeliverySync             `json:",omitempty"`
	PendingSync   *AppDeliverySync             `json:",omitempty"`
}
type Apps struct {
	Revision   uint64
	uploads    []deployment.Upload
	appEntries map[string]appEntry
	bindings   deployment.Bindings
	sources    []AppBindingSource
	network    *appNetworkState
	// diskRows are the rows of the committed book this Apps was decoded from,
	// by app key. They are read-only; appsCheckpointBody reuses a row whose
	// app did not change (apps_row_reuse.go).
	diskRows map[string]appRow
	// diskRaw are the stored bytes of those rows (nil when the book was
	// decoded without row memo).
	diskRaw map[string]json.RawMessage
	// takeover is set on a copy used to plan a deploy that may take a rollout
	// over (never stored): the generations that would leave, by key.
	takeover map[string]uint64
	// pending is the derived index of unsettled commands (apps_pending_index.go).
	pending *appPending
	// rootRaw is the stored root this Apps was decoded from, and marks the
	// marks of its row objects (decode reuses a row whose mark is the same).
	rootRaw []byte
	marks   map[string]state.ObjectsMark
	// lazy is set on an owned view: its rows are borrowed from the decoded
	// book until entry/lookup first hands one out (apps_lazy_rows.go).
	lazy *lazyRows
}

func appKey(tenant, app string) string     { return tenant + "/" + app }
func uploadKey(u deployment.Upload) string { return u.Tenant + "/" + u.User + "/" + u.ID }

func (p Policy) emptyApps() Apps {
	a := Apps{appEntries: map[string]appEntry{}, pending: &appPending{}}
	a.bindings, _ = deployment.NewBindings(p.Cluster)
	return a
}

// Apps owns its mutable control metadata. Deployment core values are immutable:
// their transitions clone before writes and their accessors own mutable output.
func (p Policy) Apps(s state.State) (Apps, error) {
	a, err := p.readOnlyApps(s)
	if err != nil {
		return p.emptyApps(), err
	}
	return a.owned()
}

func (a Apps) owned() (Apps, error) {
	// Rows are borrowed and copied one at a time when first handed out
	// (apps_lazy_rows.go), so the copy no longer costs a pass over the book.
	// Only control metadata is copied through JSON in ownEntry: the private
	// deployment records would serialize as {}, so those immutable values are
	// restored there.
	entries := make(map[string]appEntry, a.count())
	for key, entry := range a.each() {
		entries[key] = entry
	}
	sources, err := ownSources(a.sources)
	if err != nil {
		return Apps{}, err
	}
	uploads := slices.Clone(a.uploads)
	for i := range uploads {
		uploads[i].Parts = slices.Clone(uploads[i].Parts)
		for j, part := range uploads[i].Parts {
			uploads[i].Parts[j] = bytes.Clone(part)
		}
	}
	out := Apps{Revision: a.Revision, uploads: uploads, appEntries: entries, sources: sources, bindings: a.bindings, diskRows: a.diskRows, diskRaw: a.diskRaw, rootRaw: a.rootRaw, marks: a.marks, pending: a.pending.copy(), lazy: newLazyRows(a.Revision)}
	if a.network != nil {
		out.network, err = a.network.owned()
		if err != nil {
			return Apps{}, err
		}
	}
	return out, nil
}

// decodeApps returns the checked view of the stored book. Rows whose exact
// bytes already passed every check that reads only the row are taken from
// appRowsChecked (apps_rows_checked.go), and a row whose object is the one
// the previous decode read is taken from it; the checks that read other
// parts of the book or the catalog run every time.
func (p Policy) decodeApps(s state.State, rd appRootRead, revision uint64, prev *permitAppsDecode) (Apps, error) {
	if validateMode() == validateShadow {
		return p.shadowDecodeApps(s, rd, revision, prev)
	}
	return p.decodeAppsWith(s, rd, revision, validateMode() != validateFull, prev)
}

func (p Policy) decodeAppsWith(s state.State, rd appRootRead, revision uint64, rowMemo bool, prev *permitAppsDecode) (Apps, error) {
	a := p.emptyApps()
	a.diskRows = map[string]appRow{}
	a.diskRaw = map[string]json.RawMessage{}
	a.marks = map[string]state.ObjectsMark{}
	disk := rd.root
	if rd.raw == nil || disk.Schema != appRootSchema || disk.Cluster != p.Cluster || disk.Revision != revision || revision == 0 || len(disk.Uploads) > maxAppUploads || len(disk.Keys) > maxApps {
		return a, invariantFailure("book-header")
	}
	c, err := p.Catalog(s)
	if err != nil {
		return a, err
	}
	last := ""
	for _, upload := range disk.Uploads {
		key := uploadKey(upload)
		_, exists := c.Tenant(upload.Tenant)
		_, userExists := c.User(upload.User)
		if upload.Validate() != nil || key <= last || !exists || !userExists {
			return a, invariantFailure("upload")
		}
		if len(upload.Missing()) == 0 {
			if _, err := upload.Complete(); err != nil {
				return a, invariantFailure("upload-incomplete")
			}
		}
		last = key
	}
	policy := p.policyKey()
	reusable := prev != nil && prev.policy == p.ID() && prev.apps.marks != nil
	for _, rootKey := range disk.Keys {
		mark := s.ObjectsMark(appRowKey(rootKey))
		if reusable && prev.apps.marks[rootKey] == mark {
			// The row object is the one the previous decode read: its row
			// checks passed; the ones that read the catalog or the uploads
			// run again.
			if old, ok := prev.apps.lookup(rootKey); ok {
				scope := old.Inventory.Scope()
				_, exists := c.Tenant(scope.Tenant)
				_, userExists := c.User(old.Origin.Session.User)
				if !exists || !userExists || old.DeliveryInput != nil && validateAppDelivery(old, disk.Uploads) != nil {
					return a, invariantFailure("row-key app=" + rootKey)
				}
				a.setEntry(rootKey, old)
				a.diskRows[rootKey], a.diskRaw[rootKey], a.marks[rootKey] = prev.apps.diskRows[rootKey], prev.apps.diskRaw[rootKey], mark
				continue
			}
		}
		raw, err := p.readAppRow(s, rootKey, revision)
		if err != nil {
			return a, err
		}
		var row appRow
		if rowMemo {
			var ok bool
			if row, ok = canonicalAppRow(rootKey, raw); !ok {
				return a, invariantFailure("row-canonical app=" + rootKey)
			}
		} else if canonical(raw, &row) != nil {
			return a, invariantFailure("row-canonical app=" + rootKey)
		}
		var memoKey [32]byte
		if rowMemo {
			memoKey = appRowMemoKey(policy, raw)
			if hit, ok := appRowsChecked.get(rootKey, memoKey); ok {
				// Every check that reads only this row passed for these exact
				// bytes; these are the ones that read the catalog or the uploads.
				_, exists := c.Tenant(hit.Inventory.Scope().Tenant)
				_, userExists := c.User(hit.Origin.Session.User)
				key := appKey(hit.Inventory.Scope().Tenant, hit.Inventory.Scope().App)
				if key != rootKey || !exists || !userExists {
					return a, invariantFailure("row-key app=" + key)
				}
				if hit.DeliveryInput != nil && validateAppDelivery(hit, disk.Uploads) != nil {
					return a, invariantFailure("row-delivery-input app=" + key)
				}
				a.setEntry(key, hit)
				a.diskRows[key], a.diskRaw[key], a.marks[key] = row, raw, mark
				continue
			}
		}
		var delivery *deployment.Delivery
		var inventory deployment.Inventory
		if len(row.Delivery) != 0 {
			if len(row.Inventory) != 0 {
				return a, invariantFailure("row-both-forms")
			}
			d, decodeErr := deployment.DecodeDelivery(row.Delivery)
			if decodeErr != nil {
				return a, invariantFailure("row-delivery " + deployment.StoredAppRefusal(row.Delivery, nil))
			}
			delivery, inventory = &d, d.Inventory()
		} else {
			inventory, err = decodeInventoryOnce(rootKey, row.Inventory)
		}
		if err != nil {
			return a, invariantFailure("row-inventory " + deployment.StoredAppRefusal(nil, row.Inventory))
		}
		scope := inventory.Scope()
		identity, originErr := appExecutionOrigin(row.Origin, row.Sync, scope)
		if scope.Cluster != p.Cluster || row.Origin.VerifyOriginal(p.Cluster) != nil || originErr != nil {
			return a, invariantFailure("row-origin app=" + appKey(scope.Tenant, scope.App))
		}
		_, exists := c.Tenant(scope.Tenant)
		_, userExists := c.User(row.Origin.Session.User)
		key := appKey(scope.Tenant, scope.App)
		if key != rootKey || !exists || !userExists {
			return a, invariantFailure("row-key app=" + key)
		}
		execution, _ := inventory.Execution()
		active, ok := inventory.Operation(identity.Operation)
		if row.Compacted != nil {
			if ok || !validCompactedAppSource(inventory, row.Origin, row.Down, row.Sync, *row.Compacted) {
				return a, invariantFailure("row-compacted app=" + key)
			}
			active, ok = *row.Compacted, true
		}
		_, executing := inventory.Execution()
		if !ok || active.ID != identity.Operation || active.Submitter != identity.Submitter || active.Epoch != identity.Epoch || executing && execution.Scope().Actor != row.Origin.Session.User {
			return a, invariantFailure("row-operation app=" + key)
		}
		entry := appEntry{Standalone: row.Standalone, LocalEdit: row.LocalEdit, Local: row.Local, CDHistory: row.CDHistory, CDHistoryNext: row.CDHistoryNext, CDDecision: row.CDDecision, TaskRestarts: row.TaskRestarts, LastVersion: row.LastVersion, Versions: row.Versions, Inventory: inventory, Origin: row.Origin, Down: row.Down, Op: row.Op, Compacted: row.Compacted, Adopted: row.Adopted, Delivery: delivery, DeliveryInput: row.DeliveryInput, Sync: row.Sync, PendingSync: row.PendingSync}
		entry.views = &appEntryViews{key: entry.Inventory.ViewKey()}
		for _, claim := range entry.Inventory.Claims() {
			if claim.Observation != nil && !validUserRestart(entry, *claim.Observation) {
				return a, invariantFailure("row-restart-claim app=" + key)
			}
		}
		if !validStandaloneMetadata(entry.Standalone, scope) || !validStandaloneExtensionOrigin(entry) || entry.Standalone != nil && (entry.Local != nil || (entry.Delivery != nil || entry.Sync != nil) && entry.Standalone.Lifetime != "fixed") || !validCDHistory(entry) || !validCDDecision(entry.CDDecision, scope) || !validAppVersions(entry) || p.validateAppEntryDown(entry) != nil || validateTaskRestarts(entry.TaskRestarts, scope) != nil {
			return a, invariantFailure("row-metadata app=" + key)
		}
		if validateAppDelivery(entry, disk.Uploads) != nil || validateAppLocal(entry) != nil {
			return a, invariantFailure("row-delivery-input app=" + key)
		}
		a.setEntry(key, entry)
		a.diskRows[key], a.diskRaw[key], a.marks[key] = row, raw, mark
		if rowMemo {
			appRowsChecked.put(rootKey, memoKey, entry)
		}
	}
	if stray := strayRow(s, disk.Keys); stray != "" {
		return a, invariantFailure("stray-row")
	}
	if rowMemo {
		retainAppForms(disk.Keys)
	}
	a.Revision, a.uploads, a.rootRaw = revision, disk.Uploads, rd.raw
	if disk.Bindings != nil {
		a.bindings, err = deployment.DecodeBindings(disk.Bindings)
		if err != nil || a.bindings.Revision() == 0 || a.bindings.Cluster() != p.Cluster {
			return a, invariantFailure("bindings")
		}
	}
	a.sources = disk.Sources
	if disk.Network != nil {
		a.network, err = decodeAppNetwork(disk.Network, p.Cluster)
		if err != nil {
			return a, err
		}
	}
	if err := p.validateAppBindingSources(a, inputsCarryUsed(s)); err != nil {
		var c interface{ RefusalCode() string }
		if errors.As(err, &c) {
			return a, coded(c.RefusalCode(), invariantFailure("binding-sources: "+err.Error()))
		}
		return a, invariantFailure("binding-sources: " + err.Error())
	}
	if p.validateMoveAppOrigins(s, a) != nil {
		return a, invariantFailure("move-origins")
	}
	return a, nil
}

func (p Policy) appsCheckpoint(s state.State, a Apps, signedAt ...uint64) (map[string][]byte, state.Code) {
	if len(signedAt) > 1 {
		p.note("appsCheckpoint was given more than one signing time")
		return nil, state.Invalid
	}
	at := uint64(0)
	if len(signedAt) == 1 {
		at = signedAt[0]
	}
	w, why := p.appsBookWrite(s, a, at)
	if why != "" {
		p.note("the app book refuses its checkpoint: " + why)
		return nil, state.Invalid
	}
	return p.writeAppsBook(s, w, a.rootRaw, true)
}

// appsCheckpointIfChanged is appsCheckpoint for a reduction of another book
// that patches the apps book: when the patch changes no app and no shared part
// it writes nothing, so it does not move the apps root (and the CAS number
// every app report carries).
func (p Policy) appsCheckpointIfChanged(s state.State, a Apps, signedAt uint64) (map[string][]byte, state.Code) {
	w, why := p.appsBookWrite(s, a, signedAt)
	if why != "" {
		p.note("the app book refuses its checkpoint: " + why)
		return nil, state.Invalid
	}
	return p.writeAppsBook(s, w, a.rootRaw, false)
}

// appsCheckpointBody is the stored form of a, or the check that refused it
// (ExplainAppsBook names it to a person).
func (p Policy) appsCheckpointBody(s state.State, a Apps, at uint64) (appBookWrite, string) {
	return p.appsBookWrite(s, a, at)
}

func (p Policy) appsBookWrite(s state.State, a Apps, at uint64) (appBookWrite, string) {
	if a.Revision == ^uint64(0) {
		return appBookWrite{}, "REVISION_EXHAUSTED"
	}
	if a.count() > maxApps {
		return appBookWrite{}, fmt.Sprintf("TOO_MANY_APPS(%d>%d)", a.count(), maxApps)
	}
	if len(a.uploads) > maxAppUploads {
		return appBookWrite{}, fmt.Sprintf("TOO_MANY_UPLOADS(%d>%d)", len(a.uploads), maxAppUploads)
	}
	previous, previousErr := p.readOnlyApps(s)
	if previousErr != nil {
		return appBookWrite{}, "BOOK_UNREADABLE"
	}
	root := appRoot{Schema: appRootSchema, Cluster: p.Cluster, Revision: a.Revision + 1, Uploads: slices.Clone(a.uploads)}
	if a.network != nil {
		var err error
		root.Network, err = a.network.encode()
		if err != nil {
			return appBookWrite{}, "NETWORK_ENCODE"
		}
	}
	if a.bindings.Revision() != 0 {
		var err error
		root.Bindings, err = a.bindings.Encode()
		if err != nil {
			return appBookWrite{}, "BINDINGS_ENCODE"
		}
		root.Sources = a.sources
	}
	slices.SortFunc(root.Uploads, func(a, b deployment.Upload) int { return strings.Compare(uploadKey(a), uploadKey(b)) })
	root.Keys = make([]string, 0, a.count())
	for key := range a.each() {
		root.Keys = append(root.Keys, key)
	}
	slices.Sort(root.Keys)
	w := appBookWrite{Root: root, Rows: make(map[string]json.RawMessage, len(root.Keys))}
	if a.lazy != nil && a.lazy.failed {
		return appBookWrite{}, "BOOK_COPY"
	}
	for _, key := range root.Keys {
		app := key
		if appRowReuse && a.untouched(key) && a.lazy.base == previous.Revision && a.Revision == previous.Revision {
			// Never handed out and never set since the committed book was
			// decoded: it is the committed row, which passed every check
			// below when it was written. Nothing is written for it.
			if row, ok := previous.diskRows[key]; ok && previous.diskRaw[key] != nil {
				if appRowReuseVerify {
					// Tests: the borrowed row must still encode to the stored row.
					e, versionErr := captureAppVersion(a.appEntries[key])
					if versionErr != nil {
						panic("control: untouched apps row cannot be captured: app=" + app)
					}
					own := appRow{Standalone: e.Standalone, LocalEdit: e.LocalEdit, Local: ownLocalGrant(e.Local), CDDecision: e.CDDecision, TaskRestarts: e.TaskRestarts, LastVersion: e.LastVersion, Versions: e.Versions, Origin: e.Origin, Down: e.Down, Op: e.Op, Compacted: e.Compacted, Adopted: e.Adopted, DeliveryInput: e.DeliveryInput, Sync: e.Sync, PendingSync: e.PendingSync}
					fresh, why := p.freshAppRow(app, e, own, previous, at)
					if why != "" || !sameAppRow(fresh, row) {
						panic("control: untouched apps row differs from a full encode: app=" + app + " " + why)
					}
				}
				w.Rows[key] = previous.diskRaw[key]
				continue
			}
		}
		e, versionErr := captureAppVersion(a.entry(key))
		if versionErr != nil {
			return appBookWrite{}, fmt.Sprintf("VERSION_CAPTURE app=%s versions=%d", app, len(a.entry(key).Versions))
		}
		if why := appVersionsRefusal(e); why != "" {
			return appBookWrite{}, "VERSIONS_" + why + " app=" + app
		}
		if validateAppLocal(e) != nil {
			return appBookWrite{}, "LOCAL_SERVICES app=" + app
		}
		row := appRow{Standalone: e.Standalone, LocalEdit: e.LocalEdit, Local: ownLocalGrant(e.Local), CDDecision: e.CDDecision, TaskRestarts: e.TaskRestarts, LastVersion: e.LastVersion, Versions: e.Versions, Origin: e.Origin, Down: e.Down, Op: e.Op, Compacted: e.Compacted, Adopted: e.Adopted, DeliveryInput: e.DeliveryInput, Sync: e.Sync, PendingSync: e.PendingSync}
		if reused, ok := previous.reusableRow(key, a.entry(key)); ok {
			if appRowReuseVerify {
				fresh, why := p.freshAppRow(app, e, row, previous, at)
				if why != "" || !sameAppRow(fresh, reused) {
					panic("control: reused apps row differs from a full encode: app=" + app + " " + why)
				}
			}
			w.Rows[key] = previous.diskRaw[key]
			continue
		}
		row, why := p.freshAppRow(app, e, row, previous, at)
		if why != "" {
			return appBookWrite{}, why
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return appBookWrite{}, "MARSHAL app=" + app
		}
		if len(raw) > maxAppRow {
			return appBookWrite{}, fmt.Sprintf("ROW_TOO_LARGE app=%s(%d>%d)", app, len(raw), maxAppRow)
		}
		w.Rows[key] = raw
		if !bytes.Equal(raw, previous.diskRaw[key]) {
			w.Changed = append(w.Changed, key)
		}
	}
	for key := range previous.each() {
		if _, ok := w.Rows[key]; !ok {
			w.Removed = append(w.Removed, key)
		}
	}
	slices.Sort(w.Removed)
	return w, ""
}

func (p Policy) authorizeApp(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	tenant := ""
	cleanup := false
	switch op.Change.Action {
	case "standalone-extend":
		return p.authorizeStandaloneExtension(c, op)
	case "standalone-pin", "standalone-remove":
		return p.authorizeStandalone(c, op)
	case "cd-approve", "cd-reject":
		// Session and tenant read here; ManageCD or this app's approver
		// grant is the Delivery's own check (MayDecide) in the reducer.
		var q AppCDDecisionChange
		if canonical(op.Change.Payload, &q) != nil || !q.valid() {
			return access.ErrInvalid
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.Read, "")
	case "grant-cd-approver", "revoke-cd-approver":
		var q AppCDApproverChange
		if canonical(op.Change.Payload, &q) != nil || !q.valid() {
			return access.ErrInvalid
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.ManageCD, "")
	case "standalone-stop", "standalone-start", "standalone-restart", "restart-task":
		var q TaskRestartChange
		if canonical(op.Change.Payload, &q) != nil || !q.valid() {
			return access.ErrInvalid
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.Deploy, "")
	case "put-app-local-services", "clear-app-local-services":
		var q AppLocalChange
		if canonical(op.Change.Payload, &q) != nil || !q.valid(op.Change.Action) {
			return access.ErrInvalid
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.Deploy, "")
	case "override-app", "release-app-override":
		var q AppOverrideChange
		if canonical(op.Change.Payload, &q) != nil || q.Tenant == "" || q.App == "" {
			return access.ErrInvalid
		}
		if op.Change.Action == "release-app-override" {
			return c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.ManageCD)
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.ManageCD, "")
	case "sync-app", "recover-app", "replan-app", "configure-app-cd", "pause-app-cd", "resume-app-cd", "abandon-app-sync":
		var q AppCDChange
		if canonical(op.Change.Payload, &q) != nil || q.Tenant == "" || q.App == "" {
			return access.ErrInvalid
		}
		if op.Change.Action == "pause-app-cd" || op.Change.Action == "abandon-app-sync" {
			return c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.ManageCD)
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, q.Tenant, access.ManageCD, "")
	case AdoptAppAction:
		if _, ok := appAdoptOf(op.Change); !ok {
			return access.ErrInvalid
		}
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
	case "begin-app-upload":
		var v AppUploadBegin
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant = v.Tenant
	case "put-app-part":
		var v AppUploadPart
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant = v.Tenant
	case "abort-app-upload":
		var v AppUploadSelection
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	case "begin-app", "standalone-up":
		var v AppBegin
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant = v.Tenant
	case "rotate-app-history":
		var v AppHistorySelection
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	case "delete-app":
		var v AppDelete
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	case "down-app":
		var v AppDown
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	case "resume-app-retirement":
		var v AppRetirementReplay
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	case "resume-app-step":
		var v AppStepReplay
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		tenant, cleanup = v.Tenant, true
	default:
		return access.ErrInvalid
	}
	if tenant == "" {
		return access.ErrDenied
	}
	if cleanup {
		return c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, tenant, access.Deploy)
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, tenant, access.Deploy, "")
}

// AppPlanning consumes committed policy only. Features describe implemented
// declaration/adapter contracts, never an Applied/native-ready observation.
func (p Policy) AppPlanning(s state.State, actor, tenant string) (deployment.PlanningContext, error) {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return deployment.PlanningContext{}, err
	}
	return p.appPlanningFromApps(s, actor, tenant, apps)
}

// appPlanningWith is AppPlanning for a deploy of app that may take its
// rollout over ("" when it may not). The plan then keeps off the addresses of
// the running originals, even if no applied entry has used the feature yet (a
// rollout already in progress when the cluster got it), and has the room of
// the generations the takeover removes.
func (p Policy) appPlanningWith(s state.State, actor, tenant, app string) (deployment.PlanningContext, error) {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return deployment.PlanningContext{}, err
	}
	var promotes map[string]bool
	if app != "" {
		apps.takeover = map[string]uint64{}
		maps.Copy(apps.takeover, apps.entry(appKey(tenant, app)).Inventory.TakeoverFrees())
		promotes = apps.entry(appKey(tenant, app)).Inventory.TakeoverPromotes()
	}
	ctx, err := p.appPlanningFromApps(s, actor, tenant, apps)
	ctx.Promoted = promotes
	return ctx, err
}

// The caller checked apps against this exact immutable state. No grant or
// decoded view survives the call; public planning outputs still own their data.
func (p Policy) appPlanningFromApps(s state.State, actor, tenant string, apps Apps) (deployment.PlanningContext, error) {
	base, err := p.Resources(s)
	if err != nil {
		return deployment.PlanningContext{}, err
	}
	v, err := p.Volumes(s)
	if err != nil {
		return deployment.PlanningContext{}, err
	}
	projected, err := p.projectResources(s, base, apps, v)
	if err != nil || !projected.Compatible {
		return deployment.PlanningContext{}, ErrCatalog
	}
	ctx, err := p.planningResources(s, actor, tenant, projected)
	if err != nil {
		return ctx, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return ctx, err
	}
	ctx.Volumes = map[string]volumes.State{}
	ctx.ExternalRegistries, err = p.externalRegistryDefinitions(s, tenant)
	if err != nil {
		return ctx, err
	}
	ctx.Checkers, err = p.Lifecycles(s)
	if err != nil {
		return ctx, err
	}
	vault, err := p.Vault(s)
	if err != nil {
		return ctx, err
	}
	ctx.SecretRevisions = secretRevisions(vault.Trees)
	ctx.ResolveSecret = secretResolver(vault.Trees, tenant)
	members, err := p.Members(s)
	if err != nil {
		return ctx, err
	}
	ctx.CheckerProviders = map[[32]byte]bool{}
	for _, key := range members.Issuers() {
		ctx.CheckerProviders[key] = true
	}
	// Source availability is a retained-resource projection, never a TLS,
	// session issuer or command key lookup. Exact facts remain unchanged.
	for _, member := range members.Entries {
		for _, transition := range member.Keys {
			old := transition.Proof.Old
			if p.currentResourceKey(s, old, true) != ([32]byte{}) {
				ctx.CheckerProviders[old] = true
			}
		}
	}
	ctx.CheckerPrograms = map[deployment.AppScope]checker.FrozenProgram{}
	// Planning only reads accepted recipes. The returned program is cloned by
	// CheckerProgram; callers never receive the borrowed Apps internals.
	for _, entry := range apps.each() {
		if entry.Inventory.Scope().Tenant != tenant {
			continue
		}
		var plan deployment.Blueprint
		if entry.Delivery != nil {
			// Retirement may clear Execution before the original accepted CD
			// target is continued. That frozen target remains the recipe owner.
			var exists bool
			plan, exists = entry.Delivery.AcceptedPlan()
			if !exists {
				continue
			}
		} else if execution, exists := entry.Inventory.Execution(); exists {
			plan = execution.Blueprint()
		} else {
			continue
		}
		if program := plan.CheckerProgram(); program != nil {
			ctx.CheckerPrograms[plan.Scope()] = *program
		}
	}
	ctx.FixedVolumes = map[string]volumes.NativeReady{}
	shares, err := p.VolumeShares(s)
	if err != nil {
		return ctx, err
	}
	ctx.Shares = shares.planning(tenant)
	ctx.AppMemory = appMemory(apps, base.Quotas)
	for key, entry := range v.entries {
		if entry.State.Scope().Tenant == tenant {
			ctx.Volumes[key] = entry.State
			if entry.State.Fixed() && entry.State.DeleteRevision() == 0 && p.canUseFixedVolume(s, c, actor, entry) == nil {
				ctx.FixedVolumes[key] = entry.Native
			}
		}
	}
	// Advertise connected declaration/adapter inputs. Native readiness is
	// established by the original execution and current owner observations.
	ctx.Features = map[string]bool{"core": true, "inputs": true, "volumes": true, "fixed-volumes": true, "network-reference": true, "network-dns": true, "managed-dns": true, "lifecycle": true, "git-cd": true, "secret-socket": true, deployment.FeatureTaskSurge: planTaskSurge}
	// Executions begun after the observation-facts activation take fact-only
	// observations (app_facts.go).
	ctx.Features[deployment.FeatureObservationFacts] = AppFactsActive(s)
	if ctx.OldContainers, ctx.OldImages, err = p.oldContainers(s, apps, tenant); err != nil {
		return deployment.PlanningContext{}, err
	}
	return ctx, nil
}

// planTaskSurge turns on same-server surge replacement
// (devel/design/zero-downtime-apply.md Z4). Every node of a cluster since the
// R3 re-init parks and retires an original generation, so it is always on;
// only tests of the stop-first replacement path turn it off.
var planTaskSurge = true

func (p Policy) reduceApps(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind == state.ModuleReport && cmd.Key == AppsKey && strings.HasPrefix(cmd.Actor, "node/") {
		return reduceReport(appsReports, p, s, cmd)
	}
	if cmd.Kind != state.Module && cmd.Kind != state.ModuleUpload && cmd.Kind != state.ModuleAppDown || cmd.Key != AppsKey || !strings.HasPrefix(cmd.Actor, "user/") {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(c, cmd, false)
	if err != nil || p.authorizeApp(c, op) != nil {
		return nil, state.Forbidden
	}
	a, err := p.Apps(s)
	if err != nil {
		return nil, state.Invalid
	}
	change := op.Change
	if !strings.HasPrefix(change.Action, "standalone-") && change.Action != "begin-app-upload" {
		var target struct{ Tenant, App string }
		_ = json.Unmarshal(change.Payload, &target)
		if a.IsStandalone(target.Tenant, target.App) && !(progressiveCDAction(change.Action) && a.fixedProgressive(target.Tenant, target.App)) {
			return nil, state.Forbidden
		}
	}
	switch change.Action {
	case "standalone-extend":
		return p.reduceStandaloneExtension(s, a, c, op)
	case "standalone-pin", "standalone-remove":
		if op.Change.Action == "standalone-remove" {
			return p.reduceStandaloneRemove(s, a, c, op)
		}
		return p.reduceStandalonePin(s, a, op)
	case "put-app-local-services", "clear-app-local-services":
		return p.reduceAppLocal(s, a, op)
	case "cd-approve", "cd-reject":
		return p.reduceCDDecision(s, a, op)
	case "grant-cd-approver", "revoke-cd-approver":
		return p.reduceCDApprover(s, a, op)
	case "standalone-stop", "standalone-start", "standalone-restart", "restart-task":
		return p.beginTaskRestart(s, a, op)
	case "resume-app-retirement":
		return p.reduceAppRetirementReplay(s, a, op)
	case "resume-app-step":
		return p.reduceAppStepReplay(s, a, op)
	case "override-app", "release-app-override":
		return p.reduceAppOverride(s, a, op)
	case "sync-app", "recover-app", "replan-app", "configure-app-cd", "pause-app-cd", "resume-app-cd", "abandon-app-sync":
		return p.reduceUserCD(s, a, op)
	case "begin-app-upload":
		var v AppUploadBegin
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		u, err := deployment.NewUpload(v.Tenant, v.App, v.Deployment, change.Principal, v.ID, v.Length, v.Digest)
		if err != nil {
			return nil, state.Invalid
		}
		if change.Expected != 0 || len(a.uploads) >= maxAppUploads || slices.ContainsFunc(a.uploads, func(old deployment.Upload) bool { return uploadKey(old) == uploadKey(u) }) {
			if len(a.uploads) >= maxAppUploads {
				return state.Refuse(fmt.Sprintf("the cluster already has %d uploads in progress", maxAppUploads))
			}
			return nil, state.ConditionFailed // create CAS: the upload exists or expected was not 0
		}
		a.uploads = append(slices.Clone(a.uploads), u)
	case "put-app-part", "abort-app-upload":
		var v AppUploadPart
		user := change.Principal
		if change.Action == "put-app-part" {
			if canonical(change.Payload, &v) != nil {
				return nil, state.Invalid
			}
		} else {
			var selectUpload AppUploadSelection
			if canonical(change.Payload, &selectUpload) != nil {
				return nil, state.Invalid
			}
			v.Tenant, v.ID = selectUpload.Tenant, selectUpload.ID
			if selectUpload.User != "" && selectUpload.User != user {
				if !c.SystemAllowed(user) {
					return nil, state.Forbidden
				}
				user = selectUpload.User
			}
		}
		index := slices.IndexFunc(a.uploads, func(u deployment.Upload) bool {
			return u.Tenant == v.Tenant && u.User == user && u.ID == v.ID
		})
		if index < 0 {
			return state.Refuse("no upload of that ID")
		}
		if a.uploads[index].Revision != change.Expected {
			return nil, state.ConditionFailed
		}
		if a.deliveryUploadHeld(a.uploads[index]) {
			return state.Refuse("a delivery still holds the upload")
		}
		a.uploads = slices.Clone(a.uploads)
		if change.Action == "abort-app-upload" {
			if p.moveUploadHeld(s, a.uploads[index]) {
				return state.Refuse("a volume move still holds the upload")
			}
			a.uploads = slices.Delete(a.uploads, index, index+1)
		} else {
			a.uploads[index], err = a.uploads[index].Add(v.Index, v.Data)
			if err != nil {
				return nil, state.Invalid
			}
		}
	case AdoptAppAction:
		return p.reduceAppAdopt(s, a, c, op)
	case "begin-app", "standalone-up":
		var v AppBegin
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		registry, err := p.Volumes(s)
		if err != nil {
			return nil, state.Invalid
		}
		if registry.appMovePending(v.Tenant, v.App) {
			return state.Refuse("a volume move for the app is pending")
		}
		virtual, err := p.VirtualApps(s)
		if err != nil {
			p.note("the virtual app book does not read: " + err.Error())
			return nil, state.Invalid
		}
		if _, taken := virtual.Lookup(v.Tenant, v.App); taken {
			// An app and a virtual app share one name space of the tenant.
			p.note("the tenant " + v.Tenant + " has a virtual app named " + v.App + ", and an app cannot take its name")
			return state.Refuse("a virtual app has that name")
		}
		index := slices.IndexFunc(a.uploads, func(u deployment.Upload) bool {
			return u.Tenant == v.Tenant && u.User == change.Principal && u.ID == v.Upload && u.App == v.App && u.Deployment == v.Deployment
		})
		if index < 0 {
			return state.Refuse("no upload of that ID for the app and deployment")
		}
		if a.deliveryUploadHeld(a.uploads[index]) {
			return state.Refuse("a delivery still holds the upload")
		}
		if p.moveUploadHeld(s, a.uploads[index]) {
			return state.Refuse("a volume move still holds the upload")
		}
		raw, err := a.uploads[index].Complete()
		if err != nil {
			return appRefusal("the upload is not complete", err)
		}
		plan, err := deployment.DecodeBlueprint(raw)
		scope := plan.Scope()
		imported := false
		if change.Action == "begin-app" && err == nil {
			row, ok := a.lookup(appKey(v.Tenant, v.App))
			imported = ok && importedPlan(row, plan)
		}
		if err != nil || plan.HasDocumentOverrides() && !imported || scope.Cluster != p.Cluster || scope.Actor != change.Principal || scope.Tenant != v.Tenant || scope.App != v.App || scope.Deployment != v.Deployment || plan.CDDefaultNode() != v.DefaultNode {
			return nil, state.Invalid
		}
		if p.imageCacheBlueprintAvailable(s, plan) != nil {
			return appRefusal("the plan's images are not in the image cache", p.imageCacheBlueprintAvailable(s, plan))
		}
		takeoverApp := ""
		if cmd.Uses(buildinfo.From(buildinfo.AppDeploymentTakeoverV1)) {
			takeoverApp = v.App
		}
		ctx, err := p.appPlanningWith(s, change.Principal, v.Tenant, takeoverApp)
		if err != nil {
			return nil, state.Forbidden
		}
		ctx.Project, ctx.Deployment, ctx.DefaultNode = v.App, v.Deployment, v.DefaultNode
		// A begin-app holds for its tags and re-creates moved Tasks
		// (tag_replan.go). A file turning CD on keeps its tasks (CD
		// follows git, not tags).
		if _, cd := plan.DeliveryPolicy(); change.Action == "begin-app" && !cd {
			ctx.Features[deployment.FeatureTagReplan] = true
		}
		// The verdict of a shared-listener-only ingress change is the
		// entry's (AppIngressSharedRuntimeV1), the same one the diff gave.
		sharedIngress := cmd.Uses(buildinfo.From(buildinfo.AppIngressSharedRuntimeV1))
		ctx.Features[deployment.FeatureIngressSharedRuntime] = sharedIngress
		ctx.Features[deployment.FeatureFailedBase] = cmd.Uses(buildinfo.From(buildinfo.AppFailedBaseV1))
		routeSet := cmd.Uses(buildinfo.From(buildinfo.AppIngressRouteSetV1))
		ctx.Features[deployment.FeatureIngressRouteSet] = routeSet
		ctx.Features[deployment.FeatureIngressServiceSet] = true
		lineClose := cmd.Uses(buildinfo.From(buildinfo.AppIngressLineCloseV1))
		ctx.Features[deployment.FeatureIngressLineClose] = lineClose
		ctx.Features[deployment.FeatureImageFirst] = cmd.Uses(buildinfo.From(buildinfo.AppImageFirstV1))
		domainPermit := cmd.Uses(buildinfo.From(buildinfo.AppIngressDomainPermitV1))
		if plan.DomainPermit() && !domainPermit {
			return nil, state.Invalid // the plan uses a verdict the entry does not name
		}
		ctx.Features[deployment.FeatureIngressDomainPermit] = domainPermit
		memoryBudget := cmd.Uses(buildinfo.From(buildinfo.AppWorkloadMemoryBudgetV1))
		if plan.MemoryBudget() && !memoryBudget {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureMemoryBudget] = memoryBudget
		gatewayGrant := cmd.Uses(buildinfo.From(buildinfo.AppIngressGatewayGrantV1))
		if plan.GatewayGrant() && !gatewayGrant {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureIngressGatewayGrant] = gatewayGrant
		ownShare := cmd.Uses(buildinfo.From(buildinfo.AppNetworkRefOwnShareV1))
		if plan.RefOwnShare() && !ownShare {
			return nil, state.Invalid
		}
		// Only a plan that recorded the rule is compiled with it (see AppPlanArtifactWith).
		ctx.Features[deployment.FeatureNetworkRefOwnShare] = ownShare && plan.RefOwnShare()
		gatewayStep := cmd.Uses(buildinfo.From(buildinfo.AppGatewayStepNodeV1))
		if plan.GatewayStep() && !gatewayStep {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureGatewayStepNode] = gatewayStep
		gatewayApproval := cmd.Uses(buildinfo.From(buildinfo.AppGatewayApprovalV1))
		if plan.GatewayApproval() && !gatewayApproval {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureGatewayApproval] = gatewayApproval
		gatewayBackendGrant := cmd.Uses(buildinfo.From(buildinfo.AppGatewayBackendGrantV1))
		if plan.GatewayBackendGrant() && !gatewayBackendGrant {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureGatewayBackendGrant] = gatewayBackendGrant
		ingressDefaults := cmd.Uses(buildinfo.From(buildinfo.AppIngressDefaultsV1))
		if plan.IngressDefaults() && !ingressDefaults {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureIngressDefaults] = ingressDefaults
		surgeInputs := cmd.Uses(buildinfo.From(buildinfo.AppSurgeInputsV1))
		if plan.SurgeInputs() && !surgeInputs {
			return nil, state.Invalid
		}
		ctx.Features[deployment.FeatureSurgeInputs] = surgeInputs
		ctx.Features[deployment.FeatureTakeover] = cmd.Uses(buildinfo.From(buildinfo.AppDeploymentTakeoverV1))
		replaceAll := cmd.Uses(buildinfo.From(buildinfo.AppReplaceAllV1))
		if plan.ReplaceAll() && !replaceAll {
			return nil, state.Invalid
		}
		// Only a plan the user asked to replace at once is compiled with it.
		ctx.Features[deployment.FeatureReplaceAll] = replaceAll && plan.ReplaceAll()
		for _, step := range plan.Steps() {
			// plan.StepNode: the plan's own DomainPermit says whether a
			// gateway-only node needs no grant (checked against the entry's
			// feature when the plan is validated below).
			if c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, step.Action(), plan.StepNode(step)) != nil {
				return nil, state.Forbidden
			}
		}
		key := appKey(v.Tenant, v.App)
		entry, exists := a.lookup(key)
		if change.Action == "begin-app" && (v.Standalone != nil || exists && entry.Standalone != nil || plan.StandaloneName() != "") {
			return nil, state.Forbidden
		}
		if change.Action == "standalone-up" {
			if v.Standalone == nil || plan.StandaloneName() == "" || !exists && v.App != deployment.StandaloneScopeName(v.Tenant, v.Standalone.Name) || exists && (entry.Standalone == nil || entry.Standalone.Name != v.Standalone.Name || entry.Standalone.Scope != v.App) {
				return nil, state.Forbidden
			}
			node := v.DefaultNode
			for _, step := range plan.Steps() {
				if step.Kind == "task" {
					node = step.Node
				}
			}
			if !exists && standaloneQuota(a, v.Tenant, change.Principal, node, v.Standalone.Lifetime) != nil {
				return appRefusal("the standalone quota does not allow it", standaloneQuota(a, v.Tenant, change.Principal, node, v.Standalone.Lifetime))
			}
			if admitAppVolumeConsumers(plan, op.Session.Key, ctx.Volumes, a) != nil {
				return appRefusal("the plan's volume consumers are not admitted", admitAppVolumeConsumers(plan, op.Session.Key, ctx.Volumes, a))
			}
		}
		if !exists {
			if change.Expected != 0 {
				return nil, state.ConditionFailed
			}
			if a.count() >= maxApps {
				return state.Refuse(fmt.Sprintf("the cluster already has %d apps", maxApps))
			}
			if v.Target != nil && *v.Target != AppCreateTarget(p.Cluster, v.Tenant, v.App, v.Deployment) {
				return nil, state.ConditionFailed // target CAS: another intent replaced it
			}
			entry.Inventory, err = deployment.NewInventory(p.Cluster, v.Tenant, v.App, v.Deployment)
			if err != nil {
				return nil, state.Invalid
			}
		} else if v.Target != nil {
			allowed := AppBeginCASAllowed(change)
			if change.Action == "standalone-up" {
				allowed = StandaloneCASAllowed(change)
			}
			if change.Expected == 0 || !allowed || *v.Target != entry.beginTarget() || change.Expected > entry.Inventory.Revision() {
				return nil, state.ConditionFailed // target CAS: another intent replaced it
			}
		} else if entry.Inventory.Revision() != change.Expected {
			return nil, state.ConditionFailed
		}
		if change.Action == "standalone-up" {
			node := v.DefaultNode
			for _, step := range plan.Steps() {
				if step.Kind == "task" {
					node = step.Node
				}
			}
			m, err := v.Standalone.metadata(v.Tenant, change.Principal, node, op.At)
			if err != nil {
				return nil, state.Invalid
			}
			if _, cd := plan.DeliveryPolicy(); cd && m.Lifetime != "fixed" {
				return nil, state.Invalid
			}
			if entry.Standalone != nil {
				old := entry.Standalone
				if !standaloneActor(c, entry, change.Principal) || old.Cleanup != nil || old.Lifetime == "fixed" && m.Lifetime != "fixed" {
					return state.Refuse("the standalone app is being cleaned up, is not yours, or its lifetime cannot change that way")
				}
				m.Scope, m.Creator, m.Revision = old.Scope, old.Creator, old.Revision+1
			}
			entry.Standalone = &m
		}
		previousRevision := entry.Inventory.Revision()
		if entry.PendingSync != nil {
			// An accepted recreation remains owned even after positive removal
			// while its continuation is waiting on current authority/placement.
			return state.Refuse("a recreation of the app is still pending")
		}
		// The first deployment of an app registered from an export brings
		// back its continuous delivery.
		var restoreCD *AppAdoptedCD
		if change.Action == "begin-app" && entry.Adopted != nil && entry.Delivery == nil && entry.Down != nil && entry.LastVersion == 1 && len(entry.Versions) == 1 {
			restoreCD = entry.Adopted.CD
		}
		if restoreCD != nil {
			first := entry.Versions[0]
			if doc := plan.OriginalDocument(); doc == nil || !bytes.Equal(doc.Body, first.Body) {
				return state.Refuse("the first deployment of this imported app takes its stored document; start it with 'sfcli app up' before changing it")
			}
			if c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageCD, "") != nil {
				return state.Refuse("restoring the continuous delivery of this app needs the ManageCD permission")
			}
		}
		if change.Action == "begin-app" {
			// The stored document never runs without what the app kept
			// over it.
			if layers, body := importedLayers(entry); layers != nil && !importedPlan(entry, plan) {
				if doc := plan.OriginalDocument(); doc == nil || bytes.Equal(doc.Body, body) {
					return state.Refuse("the app's added services or fields changed since the plan; plan it again")
				}
			}
		}
		// Added services that a delivery takes are granted by this signed
		// request, which names them.
		named, err := BeginLocal(plan)
		if err != nil || (named == nil) != (v.Local == nil) || named != nil && (change.Action != "begin-app" || !importedPlan(entry, plan) || named.Digest != v.Local.Digest || !slices.Equal(named.Services, v.Local.Services) || plan.OriginalDocument().LocalServices.Actor != change.Principal) {
			return state.Refuse("the request does not name the added services the plan carries")
		}
		if entry.Delivery != nil {
			// A local upload never replaces the execution Git selected. A
			// file with x-sfc.cd changes only the policy (its services are
			// not deployed); a file without it turns CD off, confirmed by
			// DisableCD, and then deploys as an ordinary app.
			if c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageCD, "") != nil {
				return nil, state.Forbidden
			}
			if policy, enabled := plan.DeliveryPolicy(); enabled {
				d := *entry.Delivery
				pctx := ctx
				pctx.Actor = d.Principal()
				configured, err := d.Configure(d.Revision(), d.PolicyRevision(), c, pctx, op.Session.User, policy)
				if err != nil {
					return appRefusal("continuous delivery cannot be configured", err)
				}
				if configured.PolicyRevision() != d.PolicyRevision() {
					a, entry = clearDeliveryInput(a, entry)
				}
				entry.Delivery = &configured
				a.setEntry(key, entry)
				a.uploads = slices.Delete(slices.Clone(a.uploads), index, index+1)
				break
			}
			if !v.DisableCD || !entry.Delivery.Quiescent() {
				return state.Refuse("continuous delivery is on or not quiescent; turn it off first")
			}
			a, entry = clearDeliveryInput(a, entry)
			entry.Delivery, entry.CDDecision = nil, nil
		}
		entry.Inventory = entry.Inventory.WithIngressSharedRuntime(sharedIngress).WithIngressRouteSet(routeSet).WithIngressLineClose(lineClose).WithIngressServiceSet(true)
		if cmd.Uses(buildinfo.From(buildinfo.AppBindingNeedsV1)) {
			entry.Inventory = entry.Inventory.WithBoundNeeds(a.BoundNeeds(v.Tenant, v.App))
		}
		ctx.Action = OpID(op.Session.User, op.RequestID)
		begin := entry.Inventory.Begin
		if change.Action == "begin-app" {
			begin = entry.Inventory.BeginDeploy
		}
		entry.Inventory, err = begin(entry.Inventory.Revision(), c, ctx, plan, v.Operation, cmd.Actor, cmd.Epoch, v.Prune)
		if err != nil {
			return appRefusal("the deployment cannot begin", err)
		}
		if entry.Inventory.Revision() != previousRevision {
			entry.Origin = op
			entry = a.withOp(entry, op)
			// A new explicit app acceptance is its own source. Historical
			// recreation records keep their original signed proof separately.
			entry.Sync = nil
			entry.Down = nil
			entry.Compacted = nil
			if deliveryPolicy, enabled := plan.DeliveryPolicy(); enabled {
				if deliveryPolicy.Sync.Prune != v.Prune || c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageCD, "") != nil {
					return nil, state.Forbidden
				}
				d, attachErr := deployment.NewAcceptedDelivery(plan, entry.Inventory, c)
				if attachErr != nil {
					return appRefusal("continuous delivery cannot take the plan", attachErr)
				}
				entry.Delivery = &d
			}
			if restoreCD != nil {
				d, attachErr := deployment.NewAdoptedDelivery(plan, entry.Inventory, c, restoreCD.Policy, restoreCD.Paused, restoreCD.Approvers)
				if attachErr != nil {
					return appRefusal("continuous delivery cannot be restored", attachErr)
				}
				entry.Delivery = &d
			}
		}
		if named != nil {
			if entry.Delivery == nil {
				return state.Refuse("the added services have no continuous delivery to keep them")
			}
			entry.LocalEdit = &op
			entry.Local = &AppLocalGrant{Revision: 1, Digest: named.Digest, Services: named.Services, Origin: op}
			if entry.Local.verify(entry.Origin, entry.Inventory.Scope(), entry.Delivery.LocalServices()) != nil {
				return state.Refuse("the grant of the added services does not verify")
			}
			if p.authorizeLocalBlueprint(s, c, entry, entry.Local, plan) != nil {
				return state.Refuse("the signer may not use what the added services need")
			}
		}
		a.setEntry(key, entry)
		a.uploads = slices.Delete(slices.Clone(a.uploads), index, index+1)
	case "down-app":
		var v AppDown
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		entry, ok := a.lookup(appKey(v.Tenant, v.App))
		if !ok || entry.Standalone != nil {
			return state.Refuse("no app of that name, or it is a standalone app")
		}
		expected := change.Expected
		surgeDown := cmd.Uses(buildinfo.From(buildinfo.AppSurgeDownV1))
		// A down made without the feature that cannot finish is taken up by
		// the same request sent again.
		restart := surgeDown && entry.Down != nil && entry.Delivery == nil && entry.Inventory.SurgeDownStuck()
		if !restart && entry.Inventory.Refused() {
			// The retirement is stopped by a refused removal: this down
			// makes its command again and changes nothing else.
			current := expected == entry.Inventory.Revision() || AppDownCASAllowed(op.Change) && v.Target != nil && *v.Target == entry.downTarget() && expected < entry.Inventory.Revision()
			if !current {
				return state.Refuse("the app changed since it was read: run the command again")
			}
			entry.Inventory, err = entry.Inventory.RetryRefused(entry.Inventory.Revision(), c, change.Principal)
			if err != nil {
				return appRefusal("the refused removal cannot be made again", err)
			}
			a.setIntent(appKey(v.Tenant, v.App), entry, op)
			break
		}
		if AppDownCASAllowed(op.Change) {
			if v.Target == nil || *v.Target != entry.downTarget() || expected > entry.Inventory.Revision() || entry.Down != nil && !restart {
				return nil, state.ConditionFailed // target CAS: another intent replaced it
			}
			expected = entry.Inventory.Revision()
		} else if expected != entry.Inventory.Revision() {
			return nil, state.ConditionFailed
		}
		if restart {
			entry.Inventory, err = entry.Inventory.RestartSurgeDown(expected)
			// The same down also makes a refused removal's command again.
			if err == nil && entry.Inventory.Refused() {
				entry.Inventory, err = entry.Inventory.RetryRefused(entry.Inventory.Revision(), c, change.Principal)
			}
		} else if entry.Delivery != nil {
			ctx, contextErr := p.AppPlanning(s, op.Session.User, v.Tenant)
			if contextErr != nil {
				return appRefusal("the tenant's planning context does not read", contextErr)
			}
			carryDomainPermit(&ctx, entry)
			ctx.Features[deployment.FeatureSurgeDown] = surgeDown
			ctx.Project, ctx.Deployment, ctx.Actor = v.App, entry.Inventory.Scope().Deployment, entry.Delivery.Principal()
			d, downErr := entry.Delivery.BeginTransition(entry.Delivery.Revision(), c, ctx, op.Session.User, v.Operation, cmd.Actor, cmd.Epoch, deployment.DeliveryDown)
			if downErr != nil {
				return appRefusal("continuous delivery cannot go down", downErr)
			}
			a, entry = clearDeliveryInput(a, entry)
			entry.Delivery, entry.Inventory = &d, d.Inventory()
		} else {
			inventory := entry.Inventory
			if surgeDown {
				inventory = inventory.WithSurgeDown()
			}
			entry.Inventory, err = inventory.Retire(expected, c, change.Principal, v.Operation, cmd.Actor, cmd.Epoch, nil, true)
		}
		if err != nil {
			return appRefusal("the app cannot go down", err)
		}
		// A restarted down keeps the request its retirement was made from.
		if !restart {
			entry.Down = &op
		}
		a.setIntent(appKey(v.Tenant, v.App), entry, op)
	case "rotate-app-history":
		var v AppHistorySelection
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		if entry, exists := a.lookup(appKey(v.Tenant, v.App)); exists && entry.Delivery != nil && c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageCD) != nil {
			return nil, state.Forbidden
		}
		if entry, exists := a.lookup(appKey(v.Tenant, v.App)); exists && entry.Inventory.Revision() != change.Expected {
			return nil, state.ConditionFailed
		}
		a, err = a.rotateHistory(change.Expected, c, change.Principal, s, v)
		if err != nil {
			return state.Refuse("the app history cannot rotate yet: the app must be down and quiescent, with no live claims, bindings or pending restarts")
		}
	case "delete-app":
		var v AppDelete
		if canonical(change.Payload, &v) != nil || v.Tenant == "" || v.App == "" {
			return nil, state.Invalid
		}
		// The feature is the proof that every member has this reducer; an
		// entry without it must never change state.
		if !cmd.Features.Has(buildinfo.AppDeleteV1) {
			return nil, state.Invalid
		}
		entry, exists := a.lookup(appKey(v.Tenant, v.App))
		if !exists {
			return state.Refuse("there is no app " + v.App + " in " + v.Tenant)
		}
		if entry.Delivery != nil && c.AuthorizeSessionCleanup(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageCD) != nil {
			return nil, state.Forbidden
		}
		if entry.Inventory.Revision() != change.Expected {
			return state.Refuse("the app changed since it was read: run the command again")
		}
		volumeBook, volumeErr := p.Volumes(s)
		if volumeErr != nil {
			return nil, state.Invalid
		}
		next, view, deleted := a.deleteApp(volumeBook, v)
		if !deleted {
			return state.Refuse(appDeleteRefusal(view))
		}
		writes, code := p.appsCheckpoint(s, next, uint64(op.At))
		if code != state.Applied {
			return writes, code
		}
		// The app's own vault declaration goes with its record.
		for _, key := range a.appDeleteNamespaces(v.Tenant, v.App) {
			if s.Object(key).Present {
				writes[key] = nil
			}
		}
		return writes, code
	default:
		return nil, state.Invalid
	}
	return p.appsCheckpoint(s, a, uint64(op.At))
}

type AppView struct {
	// CannotStart is each Task the engine stopped whose start did not start
	// its container yet.
	CannotStart             []AppStartFailure               `json:",omitempty"`
	Replacement             *deployment.ReplacementProgress `json:",omitempty"`
	Tenant, App, Deployment string
	Revision                uint64
	Operation               deployment.OperationSummary
	Claims                  int
	Retirement              *AppRetirementStatus `json:",omitempty"`
	Health                  string               `json:",omitempty"`
	// HealthReason is the first cause when Health is not Healthy, for
	// status display only.
	HealthReason                  *deployment.HealthReason `json:",omitempty"`
	ObservedAt, ObservationMaxAge uint64                   `json:",omitempty"`
	DownTarget                    *[32]byte                `json:",omitempty"`
	BeginTarget                   *[32]byte                `json:",omitempty"`
	CD                            *AppCDView               `json:",omitempty"`
	ImageSourceNoLongerTrusted    bool                     `json:",omitempty"`
	// VolumeWaits says which volume of a running task has no disk, or has it
	// back and needs a restart. From the servers' reports, for display only.
	VolumeWaits []string `json:",omitempty"`
	// Facts: the active execution takes fact-only observations
	// (deployment.Execution.Facts).
	Facts bool `json:",omitempty"`
	// OpenOldForm: the run is still open and began before the activation,
	// so it keeps the old observation rules until it is brought down.
	OpenOldForm bool `json:",omitempty"`
	// Adopted says the app was registered from an export, and with which
	// default server.
	Adopted *AppAdopted `json:",omitempty"`
}
type AppRetirementStatus struct {
	ID, Status string
	Pending    *AppRetirementPending `json:",omitempty"`
	// Waiting is what an operator has to do before the retirement can go on.
	Waiting string `json:",omitempty"`
}

// One next unresolved mutation keeps ordinary app status bounded. Its digest
// identifies the immutable command without exposing its body or credentials.
type AppRetirementPending struct {
	Retirement, Key, Phase, Request string
	Command                         [32]byte
	ReplayAuthorized                bool
}
type AppUploadView struct {
	ID, App, Deployment string
	Revision            uint64
	Length              int
	Digest              [32]byte
	Missing             []int
}

func (a Apps) Page(c access.Catalog, actor, tenant, after string) ([]AppView, string, error) {
	if tenant == "" || c.Authorize(actor, tenant, access.Read, "") != nil {
		return nil, "", access.ErrDenied
	}
	var keys []string
	for key, e := range a.each() {
		if e.Standalone == nil && e.Inventory.Scope().Tenant == tenant && key > after {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var out []AppView
	for _, key := range keys {
		if len(out) == 8 {
			return out, keys[len(out)-1], nil
		}
		i := a.entry(key).Inventory
		scope := i.Scope()
		v := appView(a.entry(key), scope)
		v.ImageSourceNoLongerTrusted = i.ImageSourceNoLongerTrusted(c)
		target := a.entry(key).downTarget()
		v.DownTarget = &target
		out = append(out, v)
	}
	return out, "", nil
}

// ObservedPage evaluates stored owner signatures at the adapter's current time.
// Operation success is historical; it does not substitute for fresh health.
func (a Apps) ObservedPage(c access.Catalog, actor, tenant, after string, now uint64) ([]AppView, string, error) {
	if now == 0 {
		return nil, "", ErrCatalog
	}
	rows, next, err := a.Page(c, actor, tenant, after)
	if err != nil {
		return nil, "", err
	}
	for n := range rows {
		row := &rows[n]
		row.Health, row.ObservedAt, row.ObservationMaxAge = "Unknown", now, AppObservationMaxAge
		if row.Retirement != nil {
			continue
		}
		i := a.entry(appKey(tenant, row.App)).Inventory
		if e, ok := i.Execution(); ok && e.Status() != "Stopping" && e.Status() != "Closed" {
			row.Health, row.HealthReason = e.HealthWithReason(now)
		}
	}
	return rows, next, nil
}

func (a Apps) Uploads(c access.Catalog, actor, tenant, after string) ([]AppUploadView, string, error) {
	if c.Authorize(actor, tenant, access.Deploy, "") != nil {
		return nil, "", access.ErrDenied
	}
	var out []AppUploadView
	for _, u := range a.uploads {
		if u.Tenant == tenant && u.User == actor && u.ID > after {
			if len(out) == 8 {
				return out, out[len(out)-1].ID, nil
			}
			out = append(out, AppUploadView{u.ID, u.App, u.Deployment, u.Revision, u.Length, u.Digest, u.Missing()})
		}
	}
	return out, "", nil
}

func (a Apps) Quiescent() bool {
	if len(a.uploads) != 0 || len(a.bindings.Live()) != 0 {
		return false
	}
	if a.network != nil {
		for _, group := range a.network.Groups {
			for _, owner := range group.Owners {
				ref, known := a.network.Authority.ReferenceConsumer(owner.Reference)
				if !known || ref.Closed == nil {
					return false
				}
			}
		}
	}
	for _, e := range a.each() {
		if pendingTaskRestarts(e) || !e.Inventory.Quiescent() || e.PendingSync != nil || e.DeliveryInput != nil || e.Delivery != nil && !e.Delivery.Quiescent() {
			return false
		}
	}
	return true
}

// appsBook is the AppsKey book (books.go).
var appsBook = Book{
	Key: AppsKey,
	Actions: []string{
		"override-app", "release-app-override", "standalone-extend", "standalone-stop",
		"standalone-start", "standalone-restart", "standalone-up", "standalone-pin", "standalone-remove",
		"put-app-local-services", "clear-app-local-services", "cd-approve", "cd-reject",
		"grant-cd-approver", "revoke-cd-approver", "restart-task", "begin-app-upload", "put-app-part",
		"abort-app-upload", "begin-app", "down-app", "resume-app-retirement", "resume-app-step",
		"rotate-app-history", "delete-app", "sync-app", "recover-app", "replan-app", "configure-app-cd",
		"pause-app-cd", "resume-app-cd", "abandon-app-sync", AdoptAppAction,
	},
	Authorize:   catalogScope(Policy.authorizeApp),
	AdmitReport: Policy.admitAppsReport,
	Events:      appsEvents,
	Reduce:      byKind(map[state.CommandKind]reducer{state.Module: Policy.reduceApps, state.ModuleReport: Policy.reduceApps, state.ModuleUpload: Policy.reduceApps, state.ModuleAppDown: Policy.reduceApps}),
}

// secretRevisions digests the current value references behind an app
// service's inputs from these committed trees. No value is read.
func secretRevisions(trees map[string]secrets.Tree) func([]deployment.Source) string {
	return func(sources []deployment.Source) string {
		h := sha256.New()
		for _, source := range sources {
			_, _ = io.WriteString(h, source.Realm)
			h.Write([]byte{0})
			tree, ok := trees[source.Realm]
			if !ok {
				_, _ = io.WriteString(h, source.Object)
				h.Write([]byte{0})
				continue
			}
			tree.WriteReferences(h, source.Object)
		}
		return hex.EncodeToString(h.Sum(nil))
	}
}

// admitAppsReport admits a node report on AppsKey before it is proposed.
func (p Policy) admitAppsReport(s state.State, cmd state.Command) error {
	return admitReport(appsReports, p, s, cmd)
}

// appsEvents emits standalone, task restart and delivery/CD events for app entries that changed.
func appsEvents(p Policy, e EventInput, emit eventEmitter) error {
	if !e.rootChanged() {
		return nil
	}
	old, err := p.readOnlyApps(e.Before)
	if err != nil {
		return err
	}
	next, err := p.readOnlyApps(e.After)
	if err != nil {
		return err
	}
	keys := []string{}
	for key := range next.each() {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		n := next.entry(key)
		o := old.entry(key)
		if e.Origin != nil && e.Action == "standalone-extend" && n.Standalone != nil && n.Standalone.LastExtension != nil && n.Standalone.LastExtension.RequestID == e.Origin.RequestID {
			scope := n.Inventory.Scope()
			detail := e.Base
			detail.Value = uint64(n.Standalone.ExpiresAt)
			emit("standalone-extended", "app", eventlog.Target{Tenant: scope.Tenant, App: scope.App, Deployment: scope.Deployment, Node: n.Standalone.Node}, detail)
		}
		if e.Origin != nil && e.Action == "restart-task" {
			for _, restart := range n.TaskRestarts {
				if restart.Origin.RequestID != e.Origin.RequestID {
					continue
				}
				t := restart.Plan.Container
				d := e.Base
				emit("task-restart-requested", "app", eventlog.Target{Tenant: t.Tenant, App: t.App, Service: t.Service, Task: t.Instance, Native: t.NativeID, Node: t.Node, Generation: t.Generation, Revision: t.Revision}, d)
			}
		}
		if n.Delivery == nil {
			continue
		}
		scope := n.Inventory.Scope()
		if e.Tenant != "" && scope.Tenant != e.Tenant || e.App != "" && scope.App != e.App {
			continue
		}
		// Unchanged app entries need neither repeated status work nor events.
		if n.Delivery.Revision() == deliveryRevision(o.Delivery) && n.Inventory.Revision() == o.Inventory.Revision() {
			continue
		}
		target := eventlog.Target{Tenant: scope.Tenant, App: scope.App, Deployment: scope.Deployment}
		detail := e.Base
		detail.FromVersion = o.LastVersion
		selection, hasCandidate := n.Delivery.CandidateSelection()
		if hasCandidate {
			detail.CandidateID = hex.EncodeToString(selection.Candidate[:])
			detail.Commit = selection.Commit
		}
		oldSelection, hadCandidate := deliveryCandidate(o.Delivery)
		changedCandidate := hasCandidate && (!hadCandidate || selection.Candidate != oldSelection.Candidate)
		if changedCandidate {
			emit("cd-candidate-created", "app", target, detail)
			users, userErr := p.Catalog(e.After)
			if userErr != nil {
				return userErr
			}
			if n.Delivery.Policy().Sync.Mode != "automatic" && !n.Delivery.Rejected() && !n.Delivery.ExplicitApprovalReady(users) {
				emit("cd-approval-required", "app", target, detail)
			}
		}
		if e.Origin != nil && (e.Action == "cd-approve" || e.Action == "cd-reject") && n.CDDecision != nil && n.CDDecision.Origin.RequestID == e.Origin.RequestID {
			decision := detail
			decision.CandidateID = hex.EncodeToString(n.CDDecision.Selection.Candidate[:])
			decision.Commit = n.CDDecision.Selection.Commit
			kind := "cd-approved"
			if e.Action == "cd-reject" {
				kind = "cd-rejected"
			}
			emit(kind, "app", target, decision)
		}
		if o.Delivery != nil && o.Delivery.Paused() != n.Delivery.Paused() {
			kind := "cd-resumed"
			if n.Delivery.Paused() {
				kind = "cd-paused"
			}
			emit(kind, "app", target, detail)
		}
		newView := appView(n, scope)
		oldView := AppView{}
		if o.Delivery != nil {
			oldView = appView(o, o.Inventory.Scope())
		}
		current, previous := newView.Operation, oldView.Operation
		if running, ok := n.Delivery.Selection(); ok {
			detail.CandidateID = hex.EncodeToString(running.Candidate[:])
			detail.Commit = running.Commit
		}
		detail.Operation = current.ID
		for _, version := range n.Versions {
			if version.Operation == current.ID {
				detail.ToVersion = version.Revision
				detail.FromVersion = 0
				for _, past := range n.Versions {
					if past.Revision < version.Revision && past.Revision > detail.FromVersion {
						detail.FromVersion = past.Revision
					}
				}
				break
			}
		}
		if current.ID != "" && current.ID != previous.ID {
			emit("cd-sync-started", "app", target, detail)
		}
		if current.ID != "" && (current.ID != previous.ID || current.Status != previous.Status || current.Failed != previous.Failed) {
			if current.Status == "Succeeded" {
				emit("cd-sync-succeeded", "app", target, detail)
				if priorAppInput(n, current.ID) {
					emit("cd-rolled-back", "app", target, detail)
				}
			} else if current.Status == "Failed" || current.Failed {
				d := detail
				d.Code = "CD_EXECUTION_FAILED"
				emit("cd-sync-failed", "app", target, d)
			}
		}
		users, err := p.Catalog(e.After)
		if err != nil {
			return err
		}
		p.ObserveAppCD(e.After, next, users, &newView, e.At)
		oldUsers, err := p.Catalog(e.Before)
		if err != nil {
			return err
		}
		if o.Delivery != nil {
			p.ObserveAppCD(e.Before, old, oldUsers, &oldView, e.At)
		}
		if newView.CD != nil && newView.CD.Status != nil && newView.CD.Status.Sync == "OutOfSync" && (oldView.CD == nil || oldView.CD.Status == nil || oldView.CD.Status.Sync != "OutOfSync") {
			d := detail
			d.Code = "CD_DESIRED_DIFFERS"
			emit("cd-drift-detected", "app", target, d)
		}
	}
	return nil
}

// appRefusal is the NotMet answer for an app change that does not apply at
// this state: what was refused and the deployment's own words (root
// problem 4·5). err is from the committed state only, so every replica
// stores the same reason.
func appRefusal(what string, err error) (map[string][]byte, state.Code) {
	switch {
	case err == nil:
		return state.Refuse(what)
	case errors.Is(err, access.ErrConflict):
		return nil, state.ConditionFailed
	}
	var c interface{ RefusalCode() string }
	if errors.As(err, &c) {
		return state.RefuseCode(c.RefusalCode(), what+": "+err.Error())
	}
	return state.Refuse(what + ": " + err.Error())
}

// codedError is err with the closed refusal code of its cause (internal/
// refusal): its text is err's, unchanged, so the committed reason is too; the
// code reaches the receipt only once the state allows it (state.RefuseCode).
type codedError struct {
	err  error
	code string
}

func (e codedError) Error() string       { return e.err.Error() }
func (e codedError) Unwrap() error       { return e.err }
func (e codedError) RefusalCode() string { return e.code }

func coded(code string, err error) error { return codedError{err, code} }
