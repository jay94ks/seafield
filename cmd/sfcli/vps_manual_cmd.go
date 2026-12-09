// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
)

// A slow or failed VPS join is the admin's to handle (Jay 2026-12-10
// 00:38 KST): try the leader's SSH step again now, or log in by hand.

func vpsLoginCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "login",
		Args:  "NAME",
		Short: "Show the vendor's SSH login of a cluster-created VPS server that is still installing or joining",
		Long: `For a slow or failed join: the leader reads the login the vendor gave the
instance (user and password) and shows it with the server's address and,
once the leader has logged in, the SHA256 fingerprint of the host key it
pinned. Log in with it to look at or finish the install by hand; when the
join completes, the server goes on the usual way. The password is the
server's root login: keep it out of shared terminals and logs. Only while
the server is installing; system administrators with the vps-login
operation.`,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			q, err := vpsServerArg(args)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(c.Ctx, max(g.timeout, time.Minute))
			defer cancel()
			login, err := s.Client.QueryVPSLogin(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			if f := g.output.Format(); f != cli.Table {
				return cli.Print(c.Out, f, login, nil)
			}
			fmt.Fprintf(c.Out, "server    %s (read by %s)\nssh       ssh -p %d %s@%s\npassword  %s\n", login.Name, login.Leader, login.Port, login.User, login.Address, login.Password)
			if login.HostKey != "" {
				fmt.Fprintf(c.Out, "host key  %s (pinned by the leader)\n", login.HostKey)
			}
			return nil
		}),
	}
}

func vpsRetryJoinCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "retry-join",
		Args:  "NAME",
		Short: "Have the leader run a VPS server's SSH install and join step now",
		Long: `The leader runs the server's SSH step (install sfcd if missing, join, enable
the sfcd service) within a few seconds instead of at its next paced try. It
changes no record; 'sfcli vps logs NAME' shows what happened. Only while the
server is installing; system administrators with the vps-retry-join
operation.`,
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			q, err := vpsServerArg(args)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(c.Ctx, g.timeout)
			defer cancel()
			retry, err := s.Client.RetryVPSJoin(ctx, s.Target, s.Stored.Session, q)
			if err != nil {
				return err
			}
			if f := g.output.Format(); f != cli.Table {
				return cli.Print(c.Out, f, retry, nil)
			}
			fmt.Fprintf(c.Out, "%s: the leader %s runs the SSH step on its next round\n", retry.Name, retry.Leader)
			return nil
		}),
	}
}

func vpsServerArg(args []string) (control.VPSServerQuery, error) {
	var q control.VPSServerQuery
	if len(args) == 1 {
		q.Name = nodeid.Name(args[0])
	}
	if len(args) != 1 || !q.Valid() {
		return q, cli.Usagef("needs one server name")
	}
	return q, nil
}
