// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

func appDeleteCommand(g *globals) *cli.Command {
	var f changeFlags
	var withVolumes bool
	var confirm string
	return &cli.Command{
		Name:  "delete",
		Args:  "APP",
		Short: "Delete the record of an app that is down",
		Long: `Removes the record of an app that is already down: its history, versions and CD
policy. The name can be used for a new app right away. Volumes, networks,
secrets and routes that another app names are never touched; only this app's own
record of them goes.

The delete is refused, and nothing is written, while the app is not down, has an
open execution, retirement, upload or CD sync, or owns a volume. Each reason
names the command that clears it. --dry-run shows the reasons and what would go.

--with-volumes first deletes the volumes the app owns (their data is lost), then
the record. It asks you to type the app name; a script passes it as --confirm.`,
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, true, true)
			fs.BoolVar(&withVolumes, "with-volumes", false, "also delete the volumes the app owns (their data is lost)")
			fs.StringVar(&confirm, "confirm", "", "the app `name`, to answer the --with-volumes question without a terminal")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("delete needs one app name")
			}
			app := args[0]
			if strings.HasPrefix(app, deployment.ClusterAppPrefix) {
				return errClusterAppRoutes()
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			view, err := appDeleteView(g, c, s, tenant, app)
			if err != nil {
				return err
			}
			printAppDelete(c, view)
			onlyVolumes := len(view.Volumes) > 0 && len(view.Volumes) == len(view.Blockers)
			if len(view.Blockers) > 0 && !(withVolumes && onlyVolumes) {
				return cli.ExitError{Code: 1, Err: fmt.Errorf("%s cannot be deleted yet", app)}
			}
			if f.dryRun {
				return nil
			}
			if len(view.Volumes) > 0 {
				fmt.Fprintf(c.Err, "This deletes the volume data of %s: %s.\n", app, strings.Join(view.Volumes, ", "))
				if confirm != app {
					if err = g.Prompter(c).ConfirmName("The data cannot be brought back.", app); err != nil {
						return err
					}
				}
				for _, id := range view.Volumes {
					if err = deleteAppVolume(g, c, s, tenant, app, id); err != nil {
						return err
					}
				}
				if view, err = waitAppDeletable(g, c, s, tenant, app); err != nil {
					return err
				}
			} else if err = g.Prompter(c).Confirm(fmt.Sprintf("Delete the record of %s in %s?", app, tenant)); err != nil {
				return err
			}
			id := f.id.Get()
			fmt.Fprintf(c.Err, "Operation %s\n", id)
			result, err := g.send(c, s, change{Summary: "app delete " + app, ID: id, Action: "delete-app", Expected: f.expect(view.Revision), Payload: control.AppDelete{Tenant: tenant, App: app}})
			if err != nil {
				return sendResult(result, err)
			}
			return printApplied(c, g, id, result)
		}),
	}
}

func appDeleteView(g *globals, c *cli.Context, s *session, tenant, app string) (control.AppDeleteView, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.AppDeletePreview(ctx, s.Target, s.Stored.Session, tenant, app)
}

func printAppDelete(c *cli.Context, v control.AppDeleteView) {
	for _, b := range v.Blockers {
		fmt.Fprintf(c.Err, "blocked: %s\n", b)
	}
	if len(v.Blockers) == 0 {
		for _, r := range v.Removes {
			fmt.Fprintf(c.Err, "removes: %s\n", r)
		}
	}
	for _, k := range v.Keeps {
		fmt.Fprintf(c.Err, "keeps: %s\n", k)
	}
}

// deleteAppVolume deletes one volume the app owns and waits for it.
func deleteAppVolume(g *globals, c *cli.Context, s *session, tenant, app, id string) error {
	ref, err := parseVolumeRef(app+"/"+id, true)
	if err != nil {
		return err
	}
	ctx, cancel := g.Deadline(c)
	v, epoch, err := findVolumeView(ctx, s, tenant, ref)
	cancel()
	if err != nil {
		return err
	}
	var vf changeFlags
	return g.volumeChange(c, s, &vf, "volume delete "+ref.String(), "delete-volume", v.Revision, epoch, v.Scope)
}

// waitAppDeletable waits until the server no longer lists a blocker.
func waitAppDeletable(g *globals, c *cli.Context, s *session, tenant, app string) (control.AppDeleteView, error) {
	for {
		view, err := appDeleteView(g, c, s, tenant, app)
		if err != nil || len(view.Blockers) == 0 {
			return view, err
		}
		select {
		case <-c.Ctx.Done():
			return view, cli.ExitError{Code: exitUnknown, Err: fmt.Errorf("stopped waiting; still blocked: %s", strings.Join(view.Blockers, "; "))}
		case <-time.After(2 * time.Second):
		}
	}
}
