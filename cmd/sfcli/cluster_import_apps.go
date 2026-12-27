// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// appUpload is what registering an app needs of the cluster.
type appUpload interface {
	// change sends one change; a refusal comes back as its code and reason.
	change(id, action string, expected uint64, payload any) (string, string, error)
	// upload finds the caller's upload of that ID.
	upload(tenant, id string) (revision uint64, found bool, err error)
	warn(format string, args ...any)
}

type clusterAppUpload struct {
	x     clusterSender
	oldID string
}

func (u clusterAppUpload) change(id, action string, expected uint64, payload any) (string, string, error) {
	res, err := u.x.g.send(u.x.c, u.x.s, change{ID: id, Summary: "cluster import apps/" + u.oldID, Action: action, Expected: expected, Payload: payload})
	if res != nil && res.ReasonCode != "" {
		return res.ReasonCode, res.Reason, nil
	}
	return "", "", err
}

func (u clusterAppUpload) upload(tenant, id string) (uint64, bool, error) {
	ctx, cancel := u.x.g.Deadline(u.x.c)
	defer cancel()
	after := ""
	for {
		page, err := u.x.s.Client.AppUploadPage(ctx, u.x.s.Target, u.x.s.Stored.Session, tenant, after)
		if err != nil {
			return 0, false, err
		}
		for _, v := range page.Items {
			if v.ID == id {
				return v.Revision, true, nil
			}
		}
		if page.Next <= after {
			return 0, false, nil
		}
		after = page.Next
	}
}

func (u clusterAppUpload) warn(format string, args ...any) { fmt.Fprintf(u.x.c.Err, format, args...) }

// AdoptApp uploads the item's data and sends adopt-app. Nothing of the item
// stays uploaded unless the registration took it.
func (x clusterSender) AdoptApp(a exportbundle.Adoption) (string, string, error) {
	return adoptApp(clusterAppUpload{x, a.OldID}, a, adoptRequestID(a))
}

// appUploadID is the same for every attempt at the same item, so an attempt
// finds what an earlier one that was cut off left.
func appUploadID(a exportbundle.Adoption) string {
	sum := sha256.Sum256([]byte(a.Kind + "/" + a.OldID + "/" + a.Digest))
	return "adopt-app-" + hex.EncodeToString(sum[:16])
}

// adoptApp registers one app; attempt names the changes of this run.
func adoptApp(t appUpload, a exportbundle.Adoption, attempt string) (_, _ string, result error) {
	if len(a.Data) == 0 {
		// A later export no longer has the app: the request names only it.
		tenant, app, ok := strings.Cut(a.OldID, "/")
		if !ok {
			return "", "", fmt.Errorf("the app %s: not a tenant and an app", a.OldID)
		}
		return t.change(attempt, control.AdoptAppAction, 0, control.AppAdopt{Tenant: tenant, App: app, Operation: attempt, Adoption: a})
	}
	var d control.AppAdoptionData
	if err := json.Unmarshal(a.Data, &d); err != nil || d.Tenant == "" || d.App == "" {
		return "", "", fmt.Errorf("the app %s: its data is not an app", a.OldID)
	}
	if len(a.Data) > deployment.ArtifactMaxBytes {
		return "", "", fmt.Errorf("the app %s: its documents are larger than %d bytes", a.OldID, deployment.ArtifactMaxBytes)
	}
	upload := appUploadID(a)
	drops := 0
	drop := func() error {
		revision, found, err := t.upload(d.Tenant, upload)
		if err != nil || !found {
			return err
		}
		drops++
		code, why, err := t.change(fmt.Sprintf("%s-x%d", attempt, drops), "abort-app-upload", revision, control.AppUploadSelection{Tenant: d.Tenant, ID: upload})
		if err == nil && code != "" {
			err = fmt.Errorf("%s (%s)", code, why)
		}
		return err
	}
	if err := drop(); err != nil {
		return "", "", fmt.Errorf("the app %s: the upload an earlier attempt left cannot be discarded: %w", a.OldID, err)
	}
	registered := false
	defer func() {
		if registered {
			return
		}
		if err := drop(); err != nil {
			t.warn("warning: the upload %s of the app %s stays in the cluster until this import runs again: %v\n", upload, a.OldID, err)
		}
	}()
	refused := func(code, why string, err error) (string, string, error) {
		if err == nil {
			err = fmt.Errorf("the upload of the app %s was refused: %s (%s)", a.OldID, code, why)
		}
		return "", "", err
	}
	code, why, err := t.change(attempt+"-u", "begin-app-upload", 0, control.AppUploadBegin{Tenant: d.Tenant, App: d.App, Deployment: cmp.Or(d.Deployment, d.App), ID: upload, Length: len(a.Data), Digest: sha256.Sum256(a.Data)})
	if err != nil || code != "" {
		return refused(code, why, err)
	}
	revision := uint64(1)
	for index, start := 0, 0; start < len(a.Data); index, start = index+1, start+deployment.ArtifactPartBytes {
		code, why, err = t.change(fmt.Sprintf("%s-%d", attempt, index), "put-app-part", revision, control.AppUploadPart{Tenant: d.Tenant, ID: upload, Index: index, Data: a.Data[start:min(len(a.Data), start+deployment.ArtifactPartBytes)]})
		if err != nil || code != "" {
			return refused(code, why, err)
		}
		revision++
	}
	item := a
	item.Data = nil
	code, why, err = t.change(attempt, control.AdoptAppAction, 0, control.AppAdopt{Tenant: d.Tenant, App: d.App, Operation: upload, Upload: upload, Adoption: item})
	registered = err == nil && code == ""
	return code, why, err
}

// appReport says, for the apps of the bundle, what the import does not do:
// hosts no domain of the bundle covers, apps that were running (an adopted app
// is down until it is deployed), and services that name no server.
func appReport(out io.Writer, b exportbundle.Bundle) {
	domains := []string{}
	for _, it := range b.Items {
		if it.Kind == "domains" {
			domains = append(domains, strings.ToLower(it.OldID))
		}
	}
	covered := func(host string) bool {
		host = strings.TrimPrefix(strings.ToLower(host), "*.")
		return slices.ContainsFunc(domains, func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) })
	}
	var hosts, running, unplaced []string
	tenants := map[string][]string{}
	credentials := map[string][]string{}
	var disabled []string
	off := map[string]bool{}
	for _, it := range b.Items {
		var u access.UserAdoption
		if it.Kind == "users" && json.Unmarshal(it.Data, &u) == nil && !u.Enabled {
			off[u.ID] = true
		}
	}
	for _, it := range b.Items {
		if it.Kind != "apps" {
			continue
		}
		var d control.AppAdoptionData
		if json.Unmarshal(it.Data, &d) != nil {
			fmt.Fprintf(out, "cannot read the app %s\n", it.OldID)
			continue
		}
		if !d.Down {
			running = append(running, it.OldID)
			tenants[d.Tenant] = append(tenants[d.Tenant], d.App)
		}
		if d.CD != nil {
			for _, id := range d.CD.Approvers {
				if off[id] {
					disabled = append(disabled, id+" (app "+it.OldID+")")
				}
			}
		}
		if d.CD != nil && d.CD.Policy.Source.Credential != "" {
			name := d.Tenant + "/" + d.CD.Policy.Source.Credential
			credentials[name] = append(credentials[name], it.OldID)
		}
		var local *deployment.LocalServicesDocument
		if d.LocalDocument != "" {
			local = &deployment.LocalServicesDocument{Revision: 1, Actor: "import", Body: []byte(d.LocalDocument), Digest: sha256.Sum256([]byte(d.LocalDocument))}
		}
		input, err := deployment.RestoreAppInput([]byte(d.Document), local, deployment.AppScope{Tenant: d.Tenant, App: d.App, Deployment: d.App}, d.Overlays)
		if err != nil {
			fmt.Fprintf(out, "cannot read the document of the app %s\n", it.OldID)
			continue
		}
		if ingress := input.Sfc.Ingress; ingress != nil {
			named := []string{ingress.Host}
			for _, r := range ingress.Routes {
				named = append(append(named, r.Host), r.Aliases...)
			}
			for _, host := range named {
				if host != "" && !covered(host) {
					hosts = append(hosts, host+" (app "+it.OldID+")")
				}
			}
		}
		if d.DefaultNode == "" {
			names := []string{}
			for name, s := range input.Services {
				if s.Sfc.Node == "" && len(s.Sfc.Nodes) == 0 {
					names = append(names, name)
				}
			}
			if len(names) > 0 {
				slices.Sort(names)
				unplaced = append(unplaced, it.OldID+": "+strings.Join(names, ", "))
			}
		}
	}
	list := func(title string, rows []string) {
		if len(rows) == 0 {
			return
		}
		slices.Sort(rows)
		fmt.Fprintln(out, title)
		for _, row := range slices.Compact(rows) {
			fmt.Fprintln(out, "  "+row)
		}
	}
	list("hosts under no domain of this bundle (register them before these apps are deployed):", hosts)
	list("apps that were running (they are down until deployed):", running)
	for _, tenant := range slices.Sorted(maps.Keys(tenants)) {
		apps := tenants[tenant]
		slices.Sort(apps)
		fmt.Fprintf(out, "  start them with: sfcli app up --tenant %s %s\n", tenant, strings.Join(apps, " "))
	}
	var needed []string
	for name, apps := range credentials {
		slices.Sort(apps)
		needed = append(needed, name+" (apps "+strings.Join(apps, ", ")+")")
	}
	list("git credentials to set up in the node.yaml of the servers (continuous delivery cannot fetch without them):", needed)
	list("approvers whose account is disabled (they stay approvers and cannot approve):", disabled)
	list("services with no server in the document or the export (name a server when deploying):", unplaced)
}
