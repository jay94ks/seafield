// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// approvalCommand: the common approval list (devel/design/approvals.md).
// A decision sends the item's own command; the feature commands (domain
// requests approve, cd approve, route approve, ...) stay and send the same.
func approvalCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "approval",
		Short: "List pending approvals and approve or deny them",
		Long: `Approvals waiting on someone: route hosts under cluster domains, routes and
bridges between tenants, CD candidates and the Secret Group approvals a CD
deployment needs. An item is named KIND/ID, as list prints it.`,
		Sub: []*cli.Command{approvalListCommand(g), approvalShowCommand(g), approvalDecideCommand(g, "approve"), approvalDecideCommand(g, "deny")},
	}
}

type approvalRow struct {
	Key, State, Scope, Subject, Deciders string
	CanDecide                            bool
}

func approvalScopeText(s control.ApprovalScope) string {
	switch s.Level {
	case "app":
		return s.Tenant + "/" + s.App
	case "tenant":
		return s.Tenant
	}
	return "cluster"
}

func approvalDecidersText(d control.ApprovalDeciders) string {
	if d.Tenant != "" {
		return d.Role + " of " + d.Tenant
	}
	return d.Role
}

// readApprovals reads every page of one scope (tenant "" = the cluster).
func readApprovals(c *cli.Context, g *globals, s *session, q api.ApprovalsQuery) ([]control.Approval, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	var out []control.Approval
	for {
		page, err := s.Client.QueryApprovals(ctx, s.Target, s.Stored.Session, q)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.Next == "" || page.Next <= q.After {
			return out, nil
		}
		q.After = page.Next
	}
}

func approvalListCommand(g *globals) *cli.Command {
	var all bool
	var kinds, states repeated
	return &cli.Command{
		Name:  "list",
		Short: "List approvals: by default the pending ones you can decide",
		Long: `Without --tenant: the cluster's items (system administrators) and the
context's tenant. --all also lists items someone else decides.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&all, "all", false, "also list items you cannot decide")
			fs.Var(&kinds, "kind", "only this `KIND` (repeat): "+strings.Join(control.ApprovalKinds, ", "))
			fs.Var(&states, "state", "only this `STATE` (repeat, default pending): "+strings.Join(control.ApprovalStates, ", "))
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			q := api.ApprovalsQuery{Kinds: kinds, States: states, Mine: !all}
			if !q.Filter().Valid() {
				return cli.Usagef("unknown --kind or --state")
			}
			tenant, err := g.Tenant(s, false)
			if err != nil {
				return err
			}
			var items []control.Approval
			if g.tenant == "" {
				if items, err = readApprovals(c, g, s, q); err != nil {
					return err
				}
			}
			if tenant != "" {
				q.Tenant = tenant
				more, err := readApprovals(c, g, s, q)
				if err != nil {
					return err
				}
				for _, a := range more {
					if !slices.ContainsFunc(items, func(b control.Approval) bool { return b.Key() == a.Key() }) {
						items = append(items, a)
					}
				}
			}
			slices.SortFunc(items, func(a, b control.Approval) int { return strings.Compare(a.Key(), b.Key()) })
			rows := []approvalRow{}
			for _, a := range items {
				rows = append(rows, approvalRow{Key: a.Key(), State: a.State, Scope: approvalScopeText(a.Scope), Subject: a.Subject, Deciders: approvalDecidersText(a.Deciders), CanDecide: a.CanDecide})
			}
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"approval", "state", "scope", "subject", "decided by", "you"}}
				for _, r := range rows {
					you := ""
					if r.CanDecide {
						you = "can decide"
					}
					t.Add(r.Key, r.State, r.Scope, r.Subject, r.Deciders, you)
				}
				return t
			})
		}),
	}
}

// findApproval reads one item by KIND/ID. Every ID starts with its
// tenant, so the item is read in that tenant, in any state.
func findApproval(c *cli.Context, g *globals, s *session, key string) (control.Approval, error) {
	kind, id, ok := strings.Cut(key, "/")
	tenant, rest, _ := strings.Cut(id, "/")
	if ok && kind == control.ApprovalNodeKey {
		// A cluster item: NODE/ID. NODE is the server's name or its id (the
		// list shows the id; 'sfcli node key request' prints the name), and
		// an id need not start with a letter.
		if tenant == "" || rest == "" {
			return control.Approval{}, cli.Usagef("%q is not an approval (KIND/ID from 'sfcli approval list')", key)
		}
		node, err := g.node(c, s, tenant)
		if err != nil {
			return control.Approval{}, err
		}
		key, tenant = kind+"/"+node+"/"+rest, ""
	} else if !ok || !slices.Contains(control.ApprovalKinds, kind) || !cli.ValidID(tenant) {
		return control.Approval{}, cli.Usagef("%q is not an approval (KIND/ID from 'sfcli approval list')", key)
	}
	items, err := readApprovals(c, g, s, api.ApprovalsQuery{Tenant: tenant, Kinds: []string{kind}, States: control.ApprovalStates})
	if err != nil {
		return control.Approval{}, err
	}
	for _, a := range items {
		if a.Key() == key {
			return a, nil
		}
	}
	return control.Approval{}, fmt.Errorf("approval %s not found (it may be decided or gone; 'sfcli approval list --all --state ...' shows others)", key)
}

func approvalShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "KIND/ID",
		Short: "Show one approval",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("show needs one KIND/ID")
			}
			a, err := findApproval(c, g, s, args[0])
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), a, func() cli.Rows {
				t := cli.Rows{Header: []string{"field", "value"}}
				t.Add("approval", a.Key())
				t.Add("state", a.State)
				t.Add("scope", approvalScopeText(a.Scope))
				t.Add("subject", a.Subject)
				t.Add("effect", a.Effect)
				if a.RequestedBy != "" {
					t.Add("requested by", a.RequestedBy)
				}
				t.Add("decided by", approvalDecidersText(a.Deciders))
				t.Add("proof", a.Proof)
				t.Add("you can decide", fmt.Sprint(a.CanDecide))
				if a.Decision != nil && a.Decision.By != "" {
					t.Add("decision by", a.Decision.By)
				}
				for _, w := range a.Waiting {
					t.Add("waiting", strings.TrimSpace(w.Kind+" "+w.Op))
				}
				for _, gr := range a.Groups {
					t.Add("secret group", gr.Realm+"/"+gr.Group)
				}
				t.Add("revision", fmt.Sprint(a.Revision))
				return t
			})
		}),
	}
}

func approvalDecideCommand(g *globals, verb string) *cli.Command {
	var id cli.IDFlag
	var passwords groupPasswordFDs
	short := "Approve one approval"
	if verb == "deny" {
		short = "Deny one approval"
	}
	return &cli.Command{
		Name:  verb,
		Args:  "KIND/ID",
		Short: short,
		Long: short + `. It sends the same change as the feature's own command, at the item's
revision. A Secret Group item asks each Group's password once.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			if verb == "approve" {
				fs.Var(&passwords, "group-password-fd", "for a secret-group item, for scripts: read the password of `REALM/GROUP=FD` from that open file descriptor (repeat)")
			}
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("%s needs one KIND/ID", verb)
			}
			a, err := findApproval(c, g, s, args[0])
			if err != nil {
				return err
			}
			if a.State != control.ApprovalPending {
				return fmt.Errorf("approval %s is %s, not pending", a.Key(), a.State)
			}
			if a.Proof == "password" {
				if verb == "deny" {
					return errors.New("a Secret Group approval has no deny: reject the candidate ('sfcli cd reject') or take the app down")
				}
				parts := strings.Split(a.ID, "/")
				if len(parts) != 3 || a.Scope.App == "" {
					return errors.New("the server returned a bad secret-group item")
				}
				if _, err := hex.DecodeString(parts[2]); err != nil {
					return errors.New("the server returned a bad secret-group item")
				}
				return cdApproveSecrets(c, g, s, appCD, a.Scope.Tenant, a.Scope.App, parts[2:], "", passwords)
			}
			cmd := a.Approve
			if verb == "deny" {
				cmd = a.Deny
			}
			if !a.CanDecide || cmd == nil {
				return fmt.Errorf("you cannot decide %s; it is decided by %s", a.Key(), approvalDecidersText(a.Deciders))
			}
			impact := a.Effect
			if verb == "deny" {
				impact = "Deny: " + a.Subject + "."
			}
			ch := change{ID: id.Get(), Summary: "approval " + verb + " " + a.Key(), Action: cmd.Action, Expected: a.Revision, Payload: json.RawMessage(cmd.Payload)}
			result, err := g.confirmSend(c, s, impact, ch)
			// The decision is sent at the revision of the book that holds the
			// item. A book also holds other rows (node reports, other
			// requests), so it can move while the item stays as shown. Read
			// the item again: if it is still the same pending item, decide it
			// at the new revision under a new operation ID, a few times.
			// Only a decision the server refused for a changed condition is sent
			// again: a declined "Go ahead?", a denied or unreachable send never.
			for retry := 0; err != nil && result != nil && result.Code == state.ConditionFailed && id.String() == "" && retry < 3; retry++ {
				again, readErr := findApproval(c, g, s, a.Key())
				if readErr != nil || again.State != control.ApprovalPending || again.Subject != a.Subject || again.Revision == ch.Expected {
					break
				}
				next := again.Approve
				if verb == "deny" {
					next = again.Deny
				}
				if !again.CanDecide || next == nil || next.Action != cmd.Action || !bytes.Equal(next.Payload, cmd.Payload) {
					break
				}
				ch.ID, ch.Expected = cli.NewID(), again.Revision
				fmt.Fprintf(c.Err, "the record moved on while %s stayed pending; sending again at revision %d as operation %s\n", a.Key(), ch.Expected, ch.ID)
				result, err = g.send(c, s, ch)
			}
			if err != nil {
				return err
			}
			return printApplied(c, g, ch.ID, result)
		}),
	}
}
