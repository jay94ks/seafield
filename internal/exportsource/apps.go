// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// AppFact is one app of the old book, as the export reads it.
type AppFact struct {
	Tenant, App string
	Revision    uint64
	Standalone  bool
	Down        bool
	Body        []byte
	Overlays    []deployment.AppFieldOverlay
	LocalBody   []byte
	// DefaultNode is the server name services naming none were placed on.
	DefaultNode string
}

// AppData is the Data of an "apps" item: the declaration only. Nothing of the
// run (executions, claims, bindings, observations, history) is carried; the
// new cluster deploys the document again, after every kind it names has been
// adopted, and applies the overlays and the local services document on it as
// the old cluster did. Down says the app was not running, so it is registered
// but not started.
type AppData struct {
	Tenant, App   string
	Down          bool
	Document      string
	Overlays      []deployment.AppFieldOverlay `json:",omitempty"`
	LocalDocument string                       `json:",omitempty"`
	// DefaultNode is the server services naming none are placed on. Absent
	// when the old cluster no longer knows it; the person then names one.
	DefaultNode string `json:",omitempty"`
}

// Apps converts the app declarations. OldID is "<tenant>/<app>". It never
// stops at the first problem: every app it cannot carry is named in the one
// error it returns, so a --check shows all of them at once. A standalone
// container record is runtime, not a declaration: it is dropped and named in
// the notes, and its app is deployed again. An app whose original document was
// not retained cannot be rebuilt (the stored plan is not a document) and is
// refused with the fields that would be lost: all of them.
func Apps(all []AppFact) (records []exportbundle.Record, notes []string, err error) {
	var problems []error
	for _, a := range all {
		name := a.Tenant + "/" + a.App
		switch {
		case a.Standalone:
			notes = append(notes, fmt.Sprintf("the standalone container record %s is runtime state and is not exported; it is deployed again", name))
			continue
		case len(a.Body) == 0:
			problems = append(problems, fmt.Errorf("the app %s has no retained original document; its whole declaration (image, services, ports, volumes, routes, egress) would be lost", name))
			continue
		}
		raw, e := json.Marshal(AppData{Tenant: a.Tenant, App: a.App, Down: a.Down, Document: string(a.Body), Overlays: a.Overlays, LocalDocument: string(a.LocalBody), DefaultNode: a.DefaultNode})
		if e != nil {
			return nil, nil, e
		}
		if len(a.Overlays) > 0 || len(a.LocalBody) > 0 {
			notes = append(notes, fmt.Sprintf("the app %s carries %d overlay(s)%s on its document", name, len(a.Overlays), map[bool]string{true: " and a local services document", false: ""}[len(a.LocalBody) > 0]))
		}
		records = append(records, exportbundle.Record{OldID: name, OldRevision: max(a.Revision, 1), Data: raw})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].OldID < records[j].OldID })
	return records, notes, errors.Join(problems...)
}
