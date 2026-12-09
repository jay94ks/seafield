// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// nodeKeyCommandTree is `sfcli node key` (devel/design/node-key.md): one
// approved public key on a node's root account for at most 7 days at a time.
func nodeKeyCommandTree(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "key",
		Short: "Ask for an SSH key on a node's root account, or see it",
		Long: `A node key is one public key the node puts in root's authorized_keys
under the name seafield-node-key. It needs the node's shell to be allowed
(sfcli node shell policy) and a system administrator's approval
(sfcli approval approve node-key/NODE/ID). It lives 7 days from the request
or the last extension; the node removes it then, or at once when it is
revoked, denied or the node's shell is turned off.`,
		Sub: []*cli.Command{nodeKeyRequestCommand(g), nodeKeySelectCommand(g, "extend"), nodeKeySelectCommand(g, "revoke"), nodeKeyStatusCommand(g)},
	}
}

func nodeKeyRequestCommand(g *globals) *cli.Command {
	var f changeFlags
	var file string
	return &cli.Command{
		Name:  "request",
		Args:  "NODE",
		Short: "Ask for a public key on NODE (waits for approval)",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&file, "public-key", "", "`file` with one OpenSSH public key (- for stdin)")
			f.register(fs, false, false)
		},
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "key request")
			if err != nil {
				return err
			}
			if file == "" {
				return cli.Usagef("key request needs --public-key FILE")
			}
			var raw []byte
			if file == "-" {
				raw, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
			} else {
				raw, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			public, print, ok := control.NormalizeNodeKey(strings.TrimSpace(string(raw)))
			if !ok {
				return cli.Usagef("--public-key must hold one OpenSSH public key without options")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			// One live request per server: the change would be refused as a
			// bare condition failure, so say which one is in the way.
			// A reader who cannot list approvals gets the server's answer.
			live, _ := readApprovals(c, g, s, api.ApprovalsQuery{Kinds: []string{control.ApprovalNodeKey}, States: []string{control.ApprovalPending, control.ApprovalApproved}})
			for _, a := range live {
				on, request, _ := strings.Cut(a.ID, "/")
				if on == node && (a.State == control.ApprovalPending || a.State == control.ApprovalApproved) {
					return fmt.Errorf("%s already has a %s key request %s; revoke it first with 'sfcli node key revoke %s %s'", shown, a.State, request, shown, request)
				}
			}
			id := f.id.Get()
			fmt.Fprintf(c.Err, "key %s on %s; a system administrator approves it with: sfcli approval approve node-key/%s/%s\n", print, shown, shown, id)
			return g.apply(c, s, change{Summary: "node key request " + shown, ID: id, Action: "request-node-key",
				Payload: control.NodeKeyRequest{Node: node, PublicKey: public}}, false)
		},
	}
}

func nodeKeySelectCommand(g *globals, verb string) *cli.Command {
	var f changeFlags
	short := "Ask to extend NODE's approved key; a system administrator decides, then 7 days from the decision (its requester)"
	if verb == "revoke" {
		short = "Remove NODE's key now (its requester or a system administrator)"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "NODE ID",
		Short: short,
		Flags: func(fs *flag.FlagSet) { f.register(fs, false, false) },
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 2 || args[0] == "" || args[1] == "" || len(args[1]) > 256 {
				return cli.Usagef("key %s needs NODE and the request ID", verb)
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			// Records are kept by server id; NODE may be the name.
			node, err := g.node(c, s, args[0])
			if err != nil {
				return err
			}
			return g.apply(c, s, change{Summary: "node key " + verb + " " + g.nodeShown(c, s, node), ID: f.id.Get(), Action: verb + "-node-key",
				Payload: control.NodeKeySelection{Node: node, ID: args[1]}}, false)
		},
	}
}

func nodeKeyStatusCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "status",
		Args:  "NODE",
		Short: "Ask NODE whether it holds its node key now",
		Run: func(c *cli.Context, args []string) error {
			node, err := nodeArg(args, "key status")
			if err != nil {
				return err
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			shown := g.nodeShown(c, s, node)
			ctx, cancel := g.Deadline(c)
			defer cancel()
			st, err := s.Client.NodeKeyStatus(ctx, s.Target, s.Stored.Session, api.NodeKeyStatusQuery{Node: node})
			if err != nil {
				return err
			}
			switch {
			case st.Error != "":
				fmt.Fprintf(c.Out, "%s: not placed (%s)\n", shown, st.Error)
			case st.Placed:
				fmt.Fprintf(c.Out, "%s: placed %s (request %s) until %s\n", shown, st.Fingerprint, st.ID, time.Unix(st.Until, 0).Format(time.RFC3339))
			default:
				fmt.Fprintf(c.Out, "%s: no node key\n", shown)
			}
			return nil
		},
	}
}
