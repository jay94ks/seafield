// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

const (
	// listenerWaitsMax bounds the listeners one status answer asks about,
	// and listenerWaitsTime the whole asking.
	listenerWaitsMax  = 8
	listenerWaitsTime = 2 * time.Second
)

// listenerWaits lists, for a deploy that has not ended, the listeners that
// are applied and not healthy, each with its server and the last failed
// backend check its owner holds. It reads the owners and writes nothing.
func (r *Runtime) listenerWaits(ctx context.Context, v cluster.View, tenant, app string) []string {
	apps, err := r.controlPolicy.ReadApps(v.State)
	if err != nil {
		return nil
	}
	e, ok := apps.Execution(tenant, app)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, listenerWaitsTime)
	defer cancel()
	var out []string
	for _, step := range e.Steps() {
		if step.Kind != "ingress" || len(out) == listenerWaitsMax {
			continue
		}
		stage, found := e.Stage(step.Key)
		if o := stage.Observation; !found || o == nil || !o.Applied || o.Healthy {
			continue
		}
		observation, err := r.listenerObservation(ctx, v, step)
		out = append(out, listenerWaitLine(step, observation, err))
	}
	return out
}

func (r *Runtime) listenerObservation(ctx context.Context, v cluster.View, step deployment.Step) (ModuleObservation, error) {
	var raw []byte
	if step.Owner == r.Identity.Public {
		var err error
		if raw, err = r.observeManaged(ctx, step.Key, v); err != nil {
			return ModuleObservation{}, err
		}
	} else {
		peer, ok := r.Mesh.Peer(sfcp.Identity(step.Owner))
		if !ok || !peer.Member || peer.ID != step.Node {
			return ModuleObservation{}, sfcp.ErrAdmission
		}
		reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: "observe", Key: step.Key})
		if err != nil {
			return ModuleObservation{}, err
		}
		raw = reply.Data
	}
	return schema.Decode[ModuleObservation](raw)
}

// failedLines names the file's ingress lines that send to the service a
// failed check asked: each line's host and path.
func failedLines(step deployment.Step, failure string) string {
	service, port, ok := ingress.CheckTarget(failure)
	if !ok {
		return ""
	}
	var declaration deployment.IngressDeclaration
	if json.Unmarshal(step.Goal, &declaration) != nil {
		return ""
	}
	var out []string
	for _, r := range deployment.IngressRoutes(declaration) {
		if r.Service == service && (r.Port == port || r.Port == 0) {
			out = append(out, r.Host+r.Path)
		}
	}
	return strings.Join(out, ", ")
}

func listenerWaitLine(step deployment.Step, o ModuleObservation, err error) string {
	line := fmt.Sprintf("listener %s on %s is not healthy", step.Key, step.Node)
	switch {
	case err != nil || o.Ingress == nil:
		return line + ": its server did not answer"
	case o.Ingress.LastHealthFailure != "":
		if from := failedLines(step, o.Ingress.LastHealthFailure); from != "" {
			return line + ": " + from + " -> " + o.Ingress.LastHealthFailure
		}
		return line + ": last failed backend check: " + o.Ingress.LastHealthFailure
	case o.Ingress.Error != "":
		return line + ": " + o.Ingress.Error
	case o.Error != "":
		return line + ": " + o.Error
	}
	return line + ": no backend check has failed there (see that server's log)"
}
