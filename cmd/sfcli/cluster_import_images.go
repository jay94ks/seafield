// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// bundleImages lists, by node name and wanted image, the apps of the bundle
// that will start that image there. Apps that are down start nothing. An app
// whose images cannot be read off the bundle is named on notes and counted.
func bundleImages(notes io.Writer, b exportbundle.Bundle) (map[string]map[api.ImageWanted][]string, int, int) {
	out := map[string]map[api.ImageWanted][]string{}
	unread, unknown := 0, 0
	for _, it := range b.Items {
		if it.Kind != "apps" {
			continue
		}
		if err := appImages(notes, out, it, &unknown); err != nil {
			unread++
			fmt.Fprintf(notes, "UNREADABLE app %s: %v\n", it.OldID, err)
		}
	}
	return out, unread, unknown
}

func appImages(notes io.Writer, out map[string]map[api.ImageWanted][]string, it exportbundle.Item, unknown *int) error {
	var d control.AppAdoptionData
	if err := json.Unmarshal(it.Data, &d); err != nil {
		return fmt.Errorf("its data does not read: %w", err)
	}
	if d.Down {
		return nil
	}
	scope := deployment.AppScope{Cluster: [32]byte{1}, Tenant: d.Tenant, App: d.App, Deployment: d.Deployment}
	if scope.Deployment == "" {
		scope.Deployment = d.App
	}
	var local *deployment.LocalServicesDocument
	if d.LocalDocument != "" {
		local = &deployment.LocalServicesDocument{Revision: 1, Body: []byte(d.LocalDocument)}
	}
	input, err := deployment.RestoreAppInput([]byte(d.Document), local, scope, d.Overlays)
	if err != nil {
		return fmt.Errorf("its document does not read: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(input.Services)) {
		service := input.Services[name]
		if service.Image == "" {
			continue
		}
		// The same reading of the reference as the deploy's.
		pinned, pinErr := access.PinImage(service.Image)
		tag, isTag := deployment.TagReference(service.Image)
		if pinErr != nil && !isTag {
			return fmt.Errorf("service %s: %s is not a reference a server can read", name, service.Image)
		}
		placements, err := deployment.ServicePlacements(name, service, d.DefaultNode)
		if err != nil {
			return fmt.Errorf("service %s: %w", name, err)
		}
		for _, at := range placements {
			wanted := api.ImageWanted{Ref: pinned.Reference}
			if pinErr != nil {
				// The first deploy starts the digest the old cluster ran.
				if digest := deployment.AdoptedDigest(d.Images, at.ResourceID(), service.Image); digest != "" {
					wanted.Ref = digest
				} else {
					wanted.Ref, wanted.Task = tag, d.Tenant+"/"+d.App+"/"+name
					*unknown++
					fmt.Fprintf(notes, "NO DIGEST for app %s task %s: the export does not say what %s runs\n", it.OldID, at.ResourceID(), tag)
				}
			}
			if out[at.Node] == nil {
				out[at.Node] = map[api.ImageWanted][]string{}
			}
			if !slices.Contains(out[at.Node][wanted], it.OldID) {
				out[at.Node][wanted] = append(out[at.Node][wanted], it.OldID)
			}
		}
	}
	return nil
}

// imageChunks splits the wanted images of one node into questions.
func imageChunks(wanted []api.ImageWanted) [][]api.ImageWanted {
	var out [][]api.ImageWanted
	start := 0
	for i := range wanted {
		if !api.ImageQuestionFits(wanted[start : i+1]) {
			out = append(out, wanted[start:i])
			start = i
		}
	}
	if start < len(wanted) {
		out = append(out, wanted[start:])
	}
	return out
}

// ImageQuestions asks every node that will run an app of b which of its
// images the engine holds, and fails when one is missing, an app cannot be
// read or a node cannot be asked. Its last line is "image check: OK" or
// "image check: FAILED (...)": the cutover steps read that line, because a dry
// run beside the running old cluster fails for other reasons too.
func (t importTarget) ImageQuestions(ctx context.Context, out io.Writer, b exportbundle.Bundle) error {
	if !t.selected("apps") {
		return nil
	}
	want, unread, unknown := bundleImages(out, b)
	missing, unasked := 0, 0
	for _, node := range slices.Sorted(maps.Keys(want)) {
		wanted := slices.SortedFunc(maps.Keys(want[node]), func(a, b api.ImageWanted) int {
			return cmp.Or(cmp.Compare(a.Ref, b.Ref), cmp.Compare(a.Task, b.Task))
		})
		checked := 0
		for _, chunk := range imageChunks(wanted) {
			held, err := t.send.Images(ctx, api.AdoptCheckQuery{Node: node, Images: chunk})
			if err == nil && len(held) != len(chunk) {
				err = fmt.Errorf("the answer covers %d of %d images", len(held), len(chunk))
			}
			if err != nil {
				unasked++
				fmt.Fprintf(out, "NOT ASKED %s: %v\n", node, err)
				break
			}
			checked += len(chunk)
			for i, h := range held {
				w, apps := chunk[i], strings.Join(want[node][chunk[i]], ", ")
				switch {
				case !h.Present:
					missing++
					fmt.Fprintf(out, "MISSING image on %s: %s (app %s)\n", node, w.Ref, apps)
				case h.Old:
					fmt.Fprintf(out, "tag on %s: %s: the old container runs %s (app %s); the deploy resolves the tag again\n", node, w.Ref, h.ID, apps)
				case w.Task != "":
					fmt.Fprintf(out, "tag on %s: %s is %s (app %s); the deploy resolves the tag again\n", node, w.Ref, h.ID, apps)
				}
			}
		}
		fmt.Fprintf(out, "images checked on %s: %d of %d\n", node, checked, len(wanted))
	}
	if missing > 0 || unread > 0 || unasked > 0 || unknown > 0 {
		result := fmt.Sprintf("image check: FAILED (%d missing, %d unreadable, %d nodes not asked, %d tasks without digest)", missing, unread, unasked, unknown)
		fmt.Fprintln(out, result)
		return errors.New(result)
	}
	fmt.Fprintln(out, "image check: OK")
	return nil
}
