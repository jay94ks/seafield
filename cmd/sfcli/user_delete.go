// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// userOnOffCommand is `sfcli user disable|enable USER`: turn the whole
// account off (every session ends, nothing is removed) or on again.
func userOnOffCommand(g *globals, enable bool) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	name, short := "disable", "Turn an account off: every session ends, nothing is removed (system administrator)"
	if enable {
		name, short = "enable", "Turn an account on again (system administrator)"
	}
	return &cli.Command{
		Name:  name,
		Args:  "USER",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "change only if the account is still at this `revision`")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			username, err := userArg(args, "USER")
			if err != nil {
				return err
			}
			return changeUser(c, g, &id, &revision, username, "user "+name+" "+username, func(_ *session, u access.User) (string, any, error) {
				if u.Enabled == enable {
					return "", nil, fmt.Errorf("%s is already %sd", username, name)
				}
				return "put-user", access.User{ID: u.ID, Username: u.Username, Enabled: enable, SystemAdmin: u.SystemAdmin}, nil
			})
		}),
	}
}

// userDeleteCommand is `sfcli user delete USER`: delete a turned-off
// account. Its memberships, keys, passwords, tokens, compat passwords and
// recovery card go with it; the name may be used again at once, the
// account ID never.
func userDeleteCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var revision cli.RevisionFlag
	return &cli.Command{
		Name:  "delete",
		Args:  "USER",
		Short: "Delete a turned-off account (system administrator)",
		Long: `Delete an account that is turned off ('user disable' first). In the
same change its memberships, keys, passwords, tokens, compat passwords and
recovery card are removed. The name may be used again at once; the
account's ID is never given to another account, so what it made (a
standalone container, a build) stays and never belongs to a new account.
This cannot be undone.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.Var(&revision, "if-revision", "delete only if the account is still at this `revision`")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			username, err := userArg(args, "USER")
			if err != nil {
				return err
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			u, err := readUser(c, g, s, username)
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			plan, err := s.Client.UserDeletePlan(ctx, s.Target, s.Stored.Session, u.ID)
			cancel()
			if err != nil {
				return err
			}
			switch plan.Code {
			case "":
			case control.CodeUserEnabled:
				return fmt.Errorf("%s is turned on; run 'sfcli user disable %s' first", username, username)
			case control.CodeDeleteSelf:
				return fmt.Errorf("you cannot delete your own account")
			case control.CodeAccountTombstonesFull:
				return fmt.Errorf("the cluster keeps %d deleted account IDs and takes no more (%s)", access.MaxDeletedUsers, plan.Code)
			default:
				return fmt.Errorf("%s cannot be deleted (%s)", username, plan.Code)
			}
			rev, err := revision.Resolve(func() (uint64, error) { return plan.Revision, nil })
			if err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "Delete account %s (ID %s): its memberships, keys, passwords, tokens and recovery card go too. This cannot be undone.\n", username, u.ID)
			if n := plan.Leftovers.Total(); n != 0 {
				fmt.Fprintf(c.Err, "%d things this account made stay (standalone containers %d, build uploads %d, build jobs %d).\n", n, plan.Leftovers.Standalone, plan.Leftovers.BuildUploads, plan.Leftovers.BuildJobs)
			}
			if err = g.Prompter(c).Confirm("Delete " + username + "?"); err != nil {
				return err
			}
			if _, err = g.send(c, s, change{Summary: "user delete " + username, ID: id.Get(), Action: control.DeleteUserAction, Expected: rev, Payload: access.UserDelete{User: u.ID}}); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "user %s deleted\n", username)
			return nil
		}),
	}
}
