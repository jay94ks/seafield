// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/deployment"
)

// cdRef is what a CD command names: an app (sfcli cd) or a kept standalone
// (sfcli standalone cd). A standalone runs as a progressive app inside sfcd
// (devel/design/progressive-app.md): its CD is the app's CD on the scope
// deployment.StandaloneScopeName gives, which the app list hides, so the
// standalone commands read it from the standalone's own view and send the
// same actions to that scope. Overrides and local services are app-only.
type cdRef struct{ standalone bool }

var (
	appCD        = cdRef{}
	standaloneCD = cdRef{standalone: true}
)

// noun is the word for the target in messages and JSON keys.
func (r cdRef) noun() string {
	if r.standalone {
		return "standalone"
	}
	return "app"
}

// kind is noun with a capital letter, for table labels.
func (r cdRef) kind() string {
	if r.standalone {
		return "Standalone"
	}
	return "App"
}

// label is "app NAME" or "standalone NAME".
func (r cdRef) label(name string) string { return r.noun() + " " + name }

// title is label starting with a capital letter.
func (r cdRef) title(name string) string { return r.kind() + " " + name }

// cmd is the command line (without sfcli) of verb on name, for summaries and hints.
func (r cdRef) cmd(verb, name string) string {
	if r.standalone {
		return "standalone cd " + verb + " " + name
	}
	return "cd " + verb + " " + name
}

// scope is the app scope the actions and reads take.
func (r cdRef) scope(tenant, name string) string {
	if r.standalone {
		return deployment.StandaloneScopeName(tenant, name)
	}
	return name
}

func (r cdRef) arg(args []string, verb string, extra int) (string, error) {
	if !r.standalone {
		return cdAppArg(args, verb, extra)
	}
	if len(args) < 1 || len(args) > 1+extra || !lifecycle.ValidID(args[0]) {
		return "", cli.Usagef("%s needs a standalone name", verb)
	}
	return args[0], nil
}

// row is the target's app view with its CD.
func (r cdRef) row(c *cli.Context, g *globals, s *session, tenant, name string) (control.AppView, error) {
	if !r.standalone {
		return cdApp(c, g, s, tenant, name)
	}
	ctx, cancel := g.Deadline(c)
	defer cancel()
	views, _, err := standalonePage(ctx, s, tenant, name)
	if err != nil {
		return control.AppView{}, err
	}
	if len(views) != 1 {
		return control.AppView{}, cli.ExitError{Code: 3, Err: fmt.Errorf("standalone %s not found in tenant %s", name, tenant)}
	}
	v := views[0]
	if v.Workload.CD == nil {
		if v.Metadata.Lifetime != "fixed" {
			return v.Workload, fmt.Errorf("standalone %s is temporary; only a kept standalone can follow a Git branch ('sfcli standalone keep %s', then add x-sfc.cd and run it again)", name, name)
		}
		return v.Workload, fmt.Errorf("standalone %s has no CD policy; add x-sfc.cd to its app.yaml and run it again", name)
	}
	return v.Workload, nil
}

// standaloneCDCommand is sfcli standalone cd: the CD commands of a kept
// standalone, the same as sfcli cd for an app.
func standaloneCDCommand(g *globals) *cli.Command {
	r := standaloneCD
	return &cli.Command{
		Name:  "cd",
		Short: "Follow a Git branch with a kept standalone",
		Long: `A kept standalone (lifetime fixed) whose app.yaml has x-sfc.cd follows that
file in a Git branch, like an app: new commits become candidates, approved
by a person (sync: manual) or deployed when they pass the checks (sync:
auto). The commands are those of 'sfcli cd' with the standalone's name;
overrides and local services are for apps only. Removing the standalone
ends its CD.`,
		Sub: []*cli.Command{
			cdShowCommand(g, r),
			cdSyncCommand(g, r),
			cdDecisionCommand(g, r, "approve"),
			cdDecisionCommand(g, r, "reject"),
			cdToggleCommand(g, r, "pause"),
			cdToggleCommand(g, r, "resume"),
			cdAbandonCommand(g, r),
			cdReplanCommand(g, r),
			cdHistoryCommand(g, r),
			cdDiffCommand(g, r),
			cdApproverCommand(g, r, "add"),
			cdApproverCommand(g, r, "remove"),
		},
	}
}

// argName is the target's argument in usage lines.
func (r cdRef) argName() string {
	if r.standalone {
		return "NAME"
	}
	return "APP"
}
