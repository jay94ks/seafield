// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

// Handler settles operations of one kind with the server. Both functions
// use the operation's original ID; neither may send a new request ID.
type Handler struct {
	// Show asks the server what became of the operation and returns the
	// state and one result line to record.
	Show func(c *Context, op Op) (State, string, error)
	// Resume sends the same saved original again and follows it, for an
	// operation whose outcome is unknown or that stopped part way.
	Resume func(c *Context, op Op) (State, string, error)
}

// OpCommand builds `op list|show|resume|prune`. open opens the index; kinds
// maps each Op.Kind to its handler. tenant (may be nil) returns the tenant
// the user named with --tenant, or "" when none was named.
func OpCommand(open func() (*Ops, error), format *FormatFlag, kinds map[string]Handler, tenant func() string) *Command {
	withOps := func(run func(*Context, *Ops, []string) error) func(*Context, []string) error {
		return func(c *Context, args []string) error {
			x, err := open()
			if err != nil {
				return err
			}
			defer x.Close()
			return run(c, x, args)
		}
	}
	settle := func(c *Context, x *Ops, id string, resume bool) error {
		op, err := x.Get(id)
		if err != nil {
			return err
		}
		h, ok := kinds[op.Kind]
		call := h.Show
		if resume {
			call = h.Resume
		}
		if !ok || call == nil {
			if resume {
				return fmt.Errorf("operation %s (%s) cannot be resumed by this version of sfcli", op.ID, op.Kind)
			}
		} else if !(op.State.Final() && !resume) {
			state, detail, err := call(c, op)
			if err != nil {
				return err
			}
			if err = x.Update(op.ID, state, detail); err != nil {
				return err
			}
			if op, err = x.Get(op.ID); err != nil {
				return err
			}
		}
		return Print(c.Out, format.Format(), op, nil)
	}
	var localOnly bool
	return &Command{
		Name:  "op",
		Short: "Check and resume changes sent from this computer",
		Long: `Every change gets an operation ID before it is sent. If a command is
interrupted or its reply is lost, 'sfcli op show ID' asks the server what
happened with that same ID, and 'sfcli op resume ID' sends the same saved
request again. A new command is never needed to finish an old one.`,
		Sub: []*Command{
			{
				Name:  "list",
				Short: "List operations sent from this computer, newest first",
				Long: `Operations still sending or running are first checked with the server (the
newest ` + fmt.Sprint(listRefreshMax) + `, a few seconds each) so a settled one is not shown as unfinished
just because the command that sent it was interrupted. One that cannot be
checked (the server is not reached, the login has expired) keeps its saved
state, which is marked "(not checked)" with the reason said once on stderr and
in the "unchecked" field of -o json.

The list is what was sent from this computer, not a list from the cluster.
With --tenant, only the operations sent for that tenant are shown; operations
saved without a tenant (cluster-wide ones) are left out and counted on stderr.`,
				Flags: func(fs *flag.FlagSet) {
					fs.BoolVar(&localOnly, "local", false, "do not ask the server; show the saved states")
				},
				Run: withOps(func(c *Context, x *Ops, args []string) error {
					if len(args) != 0 {
						return Usagef("list takes no arguments")
					}
					ops, err := x.List()
					if err != nil {
						return err
					}
					if tenant != nil && tenant() != "" {
						ops = onlyTenant(c, ops, tenant())
					}
					if !localOnly {
						ops = refreshOps(c, x, ops, kinds)
						reportUnchecked(c, ops)
					}
					return Print(c.Out, format.Format(), ops, func() Rows {
						t := Rows{Header: []string{"id", "state", "created", "context", "command"}}
						for _, op := range ops {
							state := string(op.State)
							if op.Unchecked != "" {
								state += " (not checked)"
							}
							t.Add(op.ID, state, op.Created.Local().Format("2006-01-02 15:04"), op.Context, op.Summary)
						}
						return t
					})
				}),
			},
			{
				Name:  "show",
				Args:  "ID",
				Short: "Ask the server what became of an operation",
				Run: withOps(func(c *Context, x *Ops, args []string) error {
					if len(args) != 1 {
						return Usagef("show needs one operation ID")
					}
					return settle(c, x, args[0], false)
				}),
			},
			{
				Name:  "resume",
				Args:  "ID",
				Short: "Send the same saved request again and follow it",
				Run: withOps(func(c *Context, x *Ops, args []string) error {
					if len(args) != 1 {
						return Usagef("resume needs one operation ID")
					}
					return settle(c, x, args[0], true)
				}),
			},
			pruneCommand(withOps, format),
		},
	}
}

func pruneCommand(withOps func(func(*Context, *Ops, []string) error) func(*Context, []string) error, format *FormatFlag) *Command {
	var olderThan time.Duration
	var dryRun bool
	return &Command{
		Name:  "prune",
		Short: "Forget finished operations",
		Long:  "Removes finished (done or failed) operations from this computer's list. Operations still sending or running are kept.",
		Flags: func(fs *flag.FlagSet) {
			fs.DurationVar(&olderThan, "older-than", 0, "only operations finished at least this long ago, such as 168h")
			fs.BoolVar(&dryRun, "dry-run", false, "only print what would be removed")
		},
		Run: withOps(func(c *Context, x *Ops, args []string) error {
			if len(args) != 0 {
				return Usagef("prune takes no arguments")
			}
			ops, err := x.List()
			if err != nil {
				return err
			}
			removed := []Op{}
			for _, op := range ops {
				if !op.State.Final() || time.Since(op.Updated) < olderThan {
					continue
				}
				if !dryRun {
					if err := x.Remove(op.ID); err != nil && !errors.Is(err, ErrOpNotFound) {
						return err
					}
				}
				removed = append(removed, op)
			}
			return Print(c.Out, format.Format(), removed, func() Rows {
				t := Rows{Header: []string{"id", "state", "command"}}
				for _, op := range removed {
					t.Add(op.ID, op.State, op.Summary)
				}
				return t
			})
		}),
	}
}

const (
	listRefreshMax     = 16
	listRefreshTimeout = 5 * time.Second
)

// refreshOps asks the server about the newest unfinished operations and saves
// what it says, so `op list` agrees with `op show`. It only reads: no request
// is sent again. Any failure (offline, expired login, unknown kind) leaves
// that operation as saved; a list must work without the server.
func refreshOps(c *Context, x *Ops, ops []Op, kinds map[string]Handler) []Op {
	asked := 0
	for i, op := range ops {
		if op.State.Final() {
			continue
		}
		h, ok := kinds[op.Kind]
		if !ok || h.Show == nil {
			ops[i].Unchecked = "this kind of operation cannot be asked about"
			continue
		}
		if asked++; asked > listRefreshMax || c.Ctx.Err() != nil {
			for j := i; j < len(ops); j++ {
				if !ops[j].State.Final() {
					ops[j].Unchecked = "only the newest " + fmt.Sprint(listRefreshMax) + " are asked about"
				}
			}
			break
		}
		ctx, cancel := context.WithTimeout(c.Ctx, listRefreshTimeout)
		cc := *c
		cc.Ctx = ctx
		state, detail, err := h.Show(&cc, op)
		cancel()
		if err != nil {
			ops[i].Unchecked = firstLine(err.Error())
			continue
		}
		if state == op.State && detail == op.Detail {
			continue
		}
		if x.Update(op.ID, state, detail) == nil {
			if fresh, err := x.Get(op.ID); err == nil {
				ops[i] = fresh
			}
		}
	}
	return ops
}

// onlyTenant keeps the operations that were sent for the tenant. An operation
// saved without a tenant is not shown and is counted on stderr, so --tenant
// never hides it silently.
func onlyTenant(c *Context, ops []Op, tenant string) []Op {
	kept, none := ops[:0:0], 0
	for _, op := range ops {
		switch op.Tenant {
		case tenant:
			kept = append(kept, op)
		case "":
			none++
		}
	}
	if none != 0 {
		fmt.Fprintf(c.Err, "%d operation(s) saved without a tenant are not shown with --tenant %s\n", none, tenant)
	}
	return kept
}

// genericUnchecked is a reason that is about the list, not the login or the
// connection.
func genericUnchecked(reason string) bool {
	return strings.HasPrefix(reason, "this kind of operation") || strings.HasPrefix(reason, "only the newest")
}

func firstLine(s string) string {
	if n := strings.IndexByte(s, '\n'); n >= 0 {
		s = s[:n]
	}
	return s
}

// reportUnchecked says once, on stderr, how many listed operations could not
// be checked with the server and why (the first reason), so a saved state is
// never taken for the server's.
func reportUnchecked(c *Context, ops []Op) {
	n, reason := 0, ""
	for _, op := range ops {
		if op.Unchecked == "" {
			continue
		}
		n++
		// A login or a connection that failed is named before the kinds
		// and the newest-16 limit, which are no fault of the user's.
		if reason == "" || genericUnchecked(reason) && !genericUnchecked(op.Unchecked) {
			reason = op.Unchecked
		}
	}
	if n != 0 {
		fmt.Fprintf(c.Err, "%d operation(s) could not be checked with the server (%s): saved states shown\n", n, reason)
	}
}
