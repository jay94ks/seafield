// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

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
	Deployment  string
	CD          *AppCD
	CDOff       bool
	Images      []deployment.RunningImage
}

// AppCD is the continuous delivery of an app.
type AppCD struct {
	Policy    deployment.DeliveryDeclaration
	Paused    bool     `json:",omitempty"`
	Approvers []string `json:",omitempty"`
}

// AppData is the Data of an "apps" item: the declaration only. Nothing of the
// run (executions, claims, bindings, observations, history) is carried; the
// new cluster deploys the document again, after every kind it names has been
// adopted, and applies the overlays and the local services document on it as
// the old cluster did. Down says the app was not running, so it is registered
// but not started.
type AppData struct {
	Tenant, App string
	// Deployment is the app's deployment ID; absent when it is the app name.
	Deployment    string `json:",omitempty"`
	Down          bool
	Document      string
	Overlays      []deployment.AppFieldOverlay `json:",omitempty"`
	LocalDocument string                       `json:",omitempty"`
	// DefaultNode is the server services naming none are placed on. Absent
	// when the old cluster no longer knows it; the person then names one.
	DefaultNode string `json:",omitempty"`
	CD          *AppCD `json:",omitempty"`
	// Images is the digest each service that names a tag runs, so that the
	// new cluster's first deployment starts the same image.
	Images []AppImage `json:",omitempty"`
}

// AppImage is the image one service runs: Task is the service, or one Task of
// it ("service/node/rN") when its Tasks run different digests.
type AppImage struct{ Task, Ref, Digest string }

// appImages folds the Tasks of a service that run one image into one entry,
// and names the Tasks whose digest is not known.
func appImages(running []deployment.RunningImage) (images []AppImage, unknown []string) {
	service := func(task string) string { name, _, _ := strings.Cut(task, "/"); return name }
	differs := map[string]bool{}
	first := map[string]deployment.RunningImage{}
	for _, r := range running {
		name := service(r.Task)
		if f, ok := first[name]; !ok {
			first[name] = r
		} else if f.Ref != r.Ref || f.Digest != r.Digest {
			differs[name] = true
		}
	}
	for _, r := range running {
		name := service(r.Task)
		switch {
		case r.Digest == "":
			unknown = append(unknown, r.Task+" ("+r.Ref+")")
		case differs[name]:
			images = append(images, AppImage{Task: r.Task, Ref: r.Ref, Digest: r.Digest})
		case r.Task == first[name].Task:
			images = append(images, AppImage{Task: name, Ref: r.Ref, Digest: r.Digest})
		}
	}
	return images, unknown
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
	credentials := map[string][]string{}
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
		deploymentID := a.Deployment
		if deploymentID == a.App {
			deploymentID = ""
		}
		images, unknown := appImages(a.Images)
		if len(unknown) > 0 {
			notes = append(notes, fmt.Sprintf("the app %s: the image digest that runs is not known for %s; the new cluster would resolve the tag again", name, strings.Join(unknown, ", ")))
		}
		raw, e := json.Marshal(AppData{Images: images, Tenant: a.Tenant, App: a.App, Deployment: deploymentID, CD: a.CD, Down: a.Down, Document: string(a.Body), Overlays: a.Overlays, LocalDocument: string(a.LocalBody), DefaultNode: a.DefaultNode})
		if e != nil {
			return nil, nil, e
		}
		if a.CD != nil && a.CD.Policy.Source.Credential != "" {
			credential := a.Tenant + "/" + a.CD.Policy.Source.Credential
			credentials[credential] = append(credentials[credential], name)
		}
		if a.CDOff {
			notes = append(notes, fmt.Sprintf("the app %s has continuous delivery settings that are off; they are not exported", name))
		}
		if len(a.Overlays) > 0 || len(a.LocalBody) > 0 {
			notes = append(notes, fmt.Sprintf("the app %s carries %d overlay(s)%s on its document", name, len(a.Overlays), map[bool]string{true: " and a local services document", false: ""}[len(a.LocalBody) > 0]))
		}
		records = append(records, exportbundle.Record{OldID: name, OldRevision: max(a.Revision, 1), Data: raw})
	}
	for _, credential := range slices.Sorted(maps.Keys(credentials)) {
		apps := credentials[credential]
		slices.Sort(apps)
		notes = append(notes, fmt.Sprintf("set up the git credential %s in the node.yaml of the new servers (apps %s)", credential, strings.Join(apps, ", ")))
	}
	sort.Slice(records, func(i, j int) bool { return records[i].OldID < records[j].OldID })
	return records, notes, errors.Join(problems...)
}
