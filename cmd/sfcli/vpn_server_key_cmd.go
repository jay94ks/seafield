// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// vpnServerKeyCommand is `sfcli vpn server-key`: the key of the sfvd of a VPN
// entrance node (design: sfvd-key-rotation.md). Only sfvd holds it and Raft
// keeps nothing of it: a command lives in that node's memory and ends when
// sfvd reports its result, so a command here waits for the report.
func vpnServerKeyCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "server-key",
		Short: "Show, create, recreate or destroy the key of the VPN daemon on a node (system administrator)",
		Sub: []*cli.Command{
			vpnServerKeyShowCommand(g),
			vpnServerKeyChangeCommand(g, api.VPNKeyCreate, "Make the server key of a node's VPN daemon when it has none",
				"Asks sfvd to make a key when it holds none (after a destroy; a first start makes its own). Nothing changes when there is one."),
			vpnServerKeyChangeCommand(g, api.VPNKeyRecreate, "Replace the server key of a node's VPN daemon with a new one",
				"Asks sfvd to make a new key and serve with it at once. There is no overlap: every client of the entries on that node loses its session\nat that moment and must download its settings again (`vpn config`). Says \"done\" only after sfvd reports the new key in use."),
			vpnServerKeyChangeCommand(g, api.VPNKeyDestroy, "Remove the server key of a node's VPN daemon (the node serves no VPN until create)",
				"Asks sfvd to remove its key and close every seat. Its clients are cut at once and the node serves nothing until `create` or `recreate`."),
		},
	}
}

func vpnServerKeyShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "NODE",
		Short: "Show what the VPN daemon of a node reported: key, version and protocols",
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 || !lifecycle.ValidID(args[0]) {
				return cli.Usagef("expected NODE")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			r, err := s.Client.VPNKey(c.Ctx, s.Target, s.Stored.Session, api.VPNKeyQuery{Node: args[0], Op: api.VPNKeyShow})
			if err != nil {
				return fmt.Errorf("node %s could not be asked: %w", args[0], err)
			}
			printServerKey(c.Out, args[0], r)
			return nil
		}),
	}
}

func printServerKey(out io.Writer, node string, r api.VPNKeyReply) {
	switch {
	case !r.Online:
		fmt.Fprintf(out, "%s: sfvd is not running or not connected (nothing is known of its key)\n", node)
	case r.Current == "":
		fmt.Fprintf(out, "%s: sfvd %s holds no server key; protocols: %s\n", node, orElse(r.SFVD, "?"), strings.Join(r.Protocols, ", "))
	default:
		fmt.Fprintf(out, "%s: sfvd %s, server key %s (%s); protocols: %s\n", node, orElse(r.SFVD, "?"), r.Current, r.PublicKey, strings.Join(r.Protocols, ", "))
	}
}

func vpnServerKeyChangeCommand(g *globals, command, short, long string) *cli.Command {
	var wait time.Duration
	return &cli.Command{
		Name:  command,
		Args:  "NODE [--wait 90s]",
		Short: short,
		Long:  long + "\nThe command is kept in the node's memory and ends when sfvd reports; if the node restarts meanwhile, run it again.",
		Flags: func(fs *flag.FlagSet) {
			fs.DurationVar(&wait, "wait", 90*time.Second, "how long to wait for sfvd's report")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 || !lifecycle.ValidID(args[0]) {
				return cli.Usagef("expected NODE")
			}
			if wait < 5*time.Second || wait > 10*time.Minute {
				return cli.Usagef("--wait is between 5s and 10m")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			ask := func(ctx context.Context, q api.VPNKeyQuery) (api.VPNKeyReply, error) {
				return s.Client.VPNKey(ctx, s.Target, s.Stored.Session, q)
			}
			confirm := func() error { return nil }
			if command != api.VPNKeyCreate {
				confirm = func() error {
					return g.Prompter(c).Confirm(fmt.Sprintf("%s the VPN server key of %s? Its clients lose their sessions.", strings.ToUpper(command[:1])+command[1:], args[0]))
				}
			}
			return changeServerKey(c.Ctx, c.Out, ask, args[0], command, wait, time.Second, confirm)
		}),
	}
}

// changeServerKey runs one command on node's key: confirm (after saying what
// it costs), ask for it, then follow it until sfvd reports. Anything else is an
// error that says what is true.
func changeServerKey(ctx context.Context, out io.Writer, ask func(context.Context, api.VPNKeyQuery) (api.VPNKeyReply, error), node, command string, wait, poll time.Duration, confirm func() error) error {
	switch command {
	case api.VPNKeyRecreate:
		fmt.Fprintf(out, "Recreating the VPN server key of %s: users of the entries on that node must download their settings again afterwards.\n", node)
	case api.VPNKeyDestroy:
		fmt.Fprintf(out, "Destroying the VPN server key of %s: its seats close and it serves no VPN until a key is made again.\n", node)
	}
	if err := confirm(); err != nil {
		return err
	}
	start, err := ask(ctx, api.VPNKeyQuery{Node: node, Op: api.VPNKeyStart, Command: command})
	if err != nil {
		return fmt.Errorf("not done: node %s could not be asked: %w", node, err)
	}
	if start.State == "refused" || start.Request == "" {
		return fmt.Errorf("not done: %s", orElse(start.Reason, "node "+node+" did not take the command"))
	}
	fmt.Fprintf(out, "requested %s (%s); waiting for sfvd on %s (up to %s)\n", command, start.Request, node, wait)
	deadline := time.Now().Add(wait)
	var last error
	for time.Now().Before(deadline) && ctx.Err() == nil {
		r, err := ask(ctx, api.VPNKeyQuery{Node: node, Op: api.VPNKeyStatus, Request: start.Request})
		if err != nil {
			last = err
		} else {
			last = nil
			if done, err := serverKeyResult(out, node, command, start, r); done {
				return err
			}
		}
		select {
		case <-time.After(poll):
		case <-ctx.Done():
		}
	}
	// Out of time: take the command back if sfvd has not taken it.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	r, err := ask(cctx, api.VPNKeyQuery{Node: node, Op: api.VPNKeyCancel, Request: start.Request})
	switch {
	case err != nil:
		return fmt.Errorf("not confirmed: %s did not answer in time (%v); the key may or may not have changed, look with `vpn server-key show %s`", node, orElse(errText(last), err.Error()), node)
	case r.State == "cancelled":
		return fmt.Errorf("not done: sfvd on %s did not take the command within %s (is it running there?); the key is as it was", node, wait)
	case r.State == "open":
		return fmt.Errorf("not confirmed: sfvd on %s took the command but did not report within %s; look with `vpn server-key show %s` before running it again", node, wait, node)
	}
	if done, err := serverKeyResult(out, node, command, start, r); done {
		return err
	}
	return fmt.Errorf("not confirmed: %s answered %q to the last question; look with `vpn server-key show %s`", node, r.State, node)
}

// serverKeyResult says what a status means; done is true when it ends the wait.
func serverKeyResult(out io.Writer, node, command string, start, r api.VPNKeyReply) (bool, error) {
	switch r.State {
	case "done":
		if command == api.VPNKeyDestroy {
			fmt.Fprintf(out, "done: %s holds no server key now (was %s)\n", node, orElse(start.Before, "none"))
		} else {
			fmt.Fprintf(out, "done: %s serves with server key %s (was %s)\n", node, orElse(r.KeyID, r.Current), orElse(start.Before, "none"))
		}
		return true, nil
	case "failed":
		return true, fmt.Errorf("not done: sfvd could not do it (%s); the key is as it was", orElse(r.Reason, "no reason given"))
	case "cancelled":
		return true, errors.New("not done: the command was cancelled")
	case "unknown":
		return true, fmt.Errorf("not confirmed: %s forgot the command (it restarted?); look with `vpn server-key show %s` and run it again if the key did not change", node, node)
	}
	return false, nil
}

func orElse(v, d string) string {
	if v != "" {
		return v
	}
	return d
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
