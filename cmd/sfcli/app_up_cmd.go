// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

func appUpCommand(g *globals) *cli.Command {
	var node string
	var wait appWait
	var passwords groupPasswordFDs
	return &cli.Command{
		Name:  "up",
		Args:  "APP...",
		Short: "Start apps that are down, from the file the cluster keeps",
		Long: `Deploys each APP from the latest file the cluster keeps for it, in the order
given. An app that runs or is being deployed is left as it is, so the command
can be run again after a failure; a failed or cancelled deployment is started
again, and an app that is still going down is an error. Services that name no server go to --node, or to the
default server recorded when the app was imported. Services and fields that an
imported app without continuous delivery kept over its file are applied with it.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&node, "node", "", "`SERVER` for services that name none")
			fs.Var(&passwords, "group-password-fd", "for scripts: read the password of `REALM/GROUP=FD` (cluster: /GROUP) from that open file descriptor (repeat)")
			wait.register(fs)
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) == 0 {
				return cli.Usagef("up needs at least one app name")
			}
			for _, name := range args {
				if strings.HasPrefix(name, deployment.ClusterAppPrefix) {
					return errClusterAppRoutes()
				}
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			var failed []string
			var first error
			for _, name := range args {
				if err := g.upApp(c, s, tenant, name, node, &wait, passwords); err != nil {
					fmt.Fprintf(c.Err, "%s: %v\n", name, err)
					failed, first = append(failed, name), cmp.Or(first, err)
				}
			}
			if len(failed) == 0 {
				return nil
			}
			var exit cli.ExitError
			code := 1
			if errors.As(first, &exit) {
				code = exit.Code
			}
			return cli.ExitError{Code: code, Err: fmt.Errorf("not started: %s", strings.Join(failed, ", "))}
		}),
	}
}

// upApp deploys the stored file of one app that is not running.
func (g *globals) upApp(c *cli.Context, s *session, tenant, name, node string, wait *appWait, passwords groupPasswordFDs) error {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	row, found, err := composeInventory(ctx, s.Client, s.Target, s.Stored, tenant, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("there is no app %s in %s", name, tenant)
	}
	status := appStatus(row)
	start, err := upStarts(status)
	if err != nil {
		return err
	}
	if !start {
		fmt.Fprintf(c.Err, "%s is already %s; nothing to do.\n", name, status)
		return nil
	}
	if row.CD != nil {
		return fmt.Errorf("continuous delivery decides what %s runs; use 'sfcli cd sync %s'", name, name)
	}
	source, version, err := s.Client.ReadAppSource(ctx, s.Target, s.Stored.Session, tenant, control.AppSourceSelection{App: name})
	if err != nil {
		return err
	}
	// Services and fields kept over the file come back only for an imported
	// app; the server attaches them to the plan.
	if (version.OverlayLength != 0 || version.LocalLength != 0) && row.Adopted == nil {
		return fmt.Errorf("%s keeps fields or services added over its file; 'app up' cannot apply them yet", name)
	}
	if node == "" && row.Adopted != nil {
		node = row.Adopted.DefaultNode
	}
	cancel()
	if cd := adoptedCD(row); cd != nil {
		state := ""
		if cd.Paused {
			state = " (paused: it does not sync until 'sfcli cd resume')"
		}
		fmt.Fprintf(c.Err, "%s: restores its continuous delivery%s.\n", name, state)
	}
	op := (&cli.IDFlag{}).Get()
	if err = g.Record(s, "app-deploy", "app up "+name, op); err != nil {
		return err
	}
	fmt.Fprintf(c.Err, "%s: operation %s\n", name, op)
	flow := []string{"up", "--operation", op, "-p", name}
	if node != "" {
		flow = append(flow, "--node", node)
	}
	for _, group := range slices.Sorted(maps.Keys(passwords.values)) {
		flow = append(flow, "--group-password-fd", fmt.Sprintf("%s=%d", group, passwords.values[group]))
	}
	if g.noInput {
		flow = append(flow, "--no-input")
	}
	return g.runDeploy(c, s, wait, deployRun{app: name, op: op, flow: flow, document: source})
}

// adoptedCD is the continuous delivery the first deployment of an imported app
// brings back.
func adoptedCD(row control.AppView) *control.AppAdoptedCD {
	if row.Adopted == nil {
		return nil
	}
	return row.Adopted.CD
}

// upStarts says what "app up" does with an app in the given status: it starts
// one that does not run, leaves one that runs or is being deployed, and
// refuses any other.
func upStarts(status string) (bool, error) {
	switch status {
	case "down", "failed", "closed":
		return true, nil
	case "succeeded", "planned", "applying", "verifying":
		return false, nil
	case "going down", "stopping":
		return false, fmt.Errorf("it is %s; run the command again when it is down", status)
	}
	return false, fmt.Errorf("it is %s, which 'app up' does not change; see 'sfcli app show'", status)
}
