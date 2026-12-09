// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// backupStoreCommand is `sfcli backup-store`: the named places Volume backups
// are kept (devel/design/backup-stores.md). Each node has NODE/default, its
// built-in backup directory; a system administrator adds node-path stores
// (a directory on one node) and sets who may use them and how many backups
// of a Volume they keep.
func backupStoreCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "backup-store",
		Short: "List and manage the places Volume backups are kept",
		Long: `A backup store is a place Volume backups are kept. In this version every
store is a directory on one node (kind node-path), and a backup goes to a
store on the Volume's own node: sfcli volume backup create --store NAME.
Every node has the store NODE/default, its built-in backup directory.`,
		Sub: []*cli.Command{
			backupStoreListCommand(g),
			backupStoreShowCommand(g),
			backupStoreAddCommand(g),
			backupStoreSetCommand(g),
			backupStoreRemoveCommand(g),
		},
	}
}

// parseBackupStoreID reads NODE/NAME.
func parseBackupStoreID(s string) (node, name string, err error) {
	node, name, ok := strings.Cut(s, "/")
	if !ok || node == "" || name == "" || strings.Contains(name, "/") {
		return "", "", cli.Usagef("%q is not a backup store; write NODE/NAME, such as jay2/default", s)
	}
	return node, name, nil
}

func backupStoresNow(c *cli.Context, g *globals, s *session, tenant string) (control.BackupStoresView, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	return s.Client.BackupStores(ctx, s.Target, s.Stored.Session, control.BackupStoresQuery{Tenant: tenant})
}

func backupStoreTenantsText(x control.BackupStoreView, admin bool) string {
	switch {
	case !admin:
		return "-"
	case x.AllTenants:
		return "all"
	case len(x.Tenants) == 0:
		return "none"
	}
	return strings.Join(x.Tenants, ",")
}

func backupStoreKeepText(keep uint32) string {
	if keep == 0 {
		return "all"
	}
	return fmt.Sprintf("%d per volume", keep)
}

func backupStorePathText(x control.BackupStoreView, admin bool) string {
	switch {
	case !admin:
		return "-"
	case x.Path == "":
		return "(built-in)"
	}
	return x.Path
}

func backupStoreListCommand(g *globals) *cli.Command {
	var tenant string
	return &cli.Command{
		Name:  "list",
		Short: "List backup stores (all, or with --usable-by the ones that tenant may use)",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&tenant, "usable-by", "", "list only the stores this `tenant` may use")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			v, err := backupStoresNow(c, g, s, tenant)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				rows := cli.Rows{Header: []string{"store", "kind", "path", "tenants", "keep", "backups", "size"}}
				for _, x := range v.Stores {
					backups, size := "-", "-"
					if v.Admin {
						backups, size = fmt.Sprint(x.Backups), cli.Size(x.Bytes).String()
					}
					rows.Add(x.ID(), x.Kind, backupStorePathText(x, v.Admin), backupStoreTenantsText(x, v.Admin), backupStoreKeepText(x.Keep), backups, size)
				}
				return rows
			})
		}),
	}
}

func backupStoreShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "NODE/NAME",
		Short: "Show one backup store (system administrator)",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("show needs one store NODE/NAME")
			}
			node, name, err := parseBackupStoreID(args[0])
			if err != nil {
				return err
			}
			if node, err = g.node(c, s, node); err != nil {
				return err
			}
			v, err := backupStoresNow(c, g, s, "")
			if err != nil {
				return err
			}
			i := slices.IndexFunc(v.Stores, func(x control.BackupStoreView) bool { return x.Node == node && x.Name == name })
			if i < 0 {
				return fmt.Errorf("backup store %s not found", args[0])
			}
			x := v.Stores[i]
			return cli.Print(c.Out, g.output.Format(), x, func() cli.Rows {
				rows := cli.Rows{Header: []string{"field", "value"}}
				rows.Add("store", x.ID())
				rows.Add("kind", x.Kind)
				rows.Add("path", backupStorePathText(x, true))
				rows.Add("tenants", backupStoreTenantsText(x, true))
				rows.Add("keep", backupStoreKeepText(x.Keep))
				rows.Add("backups", fmt.Sprintf("%d (%s)", x.Backups, cli.Size(x.Bytes)))
				return rows
			})
		}),
	}
}

func backupStoreChange(c *cli.Context, g *globals, s *session, id cli.IDFlag, summary, action string, revision uint64, payload any) error {
	opID := id.Get()
	if _, err := g.send(c, s, change{Summary: "backup-store " + summary, ID: opID, Action: action, Expected: revision, Payload: payload}); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "backup stores changed: revision %d -> %d (%s)\n", revision, revision+1, opID)
	return nil
}

func sortedTenants(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func backupStoreAddCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var path string
	var tenants listFlag
	var all bool
	var keep uint
	return &cli.Command{
		Name:  "add",
		Args:  "NODE/NAME --path DIR [--all-tenants | --allow-tenant T]... [--keep N]",
		Short: "Add a directory on one node as a backup store (system administrator)",
		Long: `The node makes DIR (0700) when it first keeps a backup there. DIR may not be
in a system directory, in sfcd's own state, or in or over a storage path of
that node. It never changes afterwards; to move a store, add another one.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.StringVar(&path, "path", "", "absolute `directory` on the node")
			fs.Var(&tenants, "allow-tenant", "a `tenant` that may keep backups here; repeat for more")
			fs.BoolVar(&all, "all-tenants", false, "every tenant may keep backups here")
			fs.UintVar(&keep, "keep", 0, "backups of one volume to keep; older ones are deleted (0 keeps all)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("add needs one store NODE/NAME, such as: sfcli backup-store add jay2/disk2 --path /mnt/disk2/backups --all-tenants")
			}
			node, name, err := parseBackupStoreID(args[0])
			if err != nil {
				return err
			}
			if !control.ValidBackupStorePath(path) {
				return cli.Usagef("--path must be an absolute, clean directory such as /mnt/disk2/backups")
			}
			if all && len(tenants) != 0 || keep > control.MaxBackupStoreKeep {
				return cli.Usagef("give --all-tenants or --allow-tenant, not both; --keep is 0..%d", control.MaxBackupStoreKeep)
			}
			v, err := backupStoresNow(c, g, s, "")
			if err != nil {
				return err
			}
			q := control.BackupStoreAdd{Kind: control.BackupStoreNodePath, Node: node, Name: name, Path: path, AllTenants: all, Tenants: sortedTenants(tenants), Keep: uint32(keep)}
			if len(q.Tenants) == 0 {
				q.Tenants = nil
			}
			return backupStoreChange(c, g, s, id, "add "+args[0], control.AddBackupStoreAction, v.Revision, q)
		}),
	}
}

func backupStoreSetCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var add, remove listFlag
	var all string
	var keep int
	return &cli.Command{
		Name:  "set",
		Args:  "NODE/NAME [--all-tenants=true|false] [--add-tenant T]... [--remove-tenant T]... [--keep N]",
		Short: "Change who may use a backup store and how many backups it keeps (system administrator)",
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.StringVar(&all, "all-tenants", "", "true lets every tenant use the store; false limits it to its tenant list")
			fs.Var(&add, "add-tenant", "let this `tenant` keep backups here; repeat for more")
			fs.Var(&remove, "remove-tenant", "stop this `tenant` from keeping new backups here; repeat for more")
			fs.IntVar(&keep, "keep", -1, "backups of one volume to keep; older ones are deleted (0 keeps all)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("set needs one store NODE/NAME")
			}
			node, name, err := parseBackupStoreID(args[0])
			if err != nil {
				return err
			}
			q := control.BackupStoreSet{Node: node, Name: name, AddTenants: sortedTenants(add), RemoveTenants: sortedTenants(remove)}
			if len(q.AddTenants) == 0 {
				q.AddTenants = nil
			}
			if len(q.RemoveTenants) == 0 {
				q.RemoveTenants = nil
			}
			switch all {
			case "":
			case "true", "false":
				on := all == "true"
				q.AllTenants = &on
			default:
				return cli.Usagef("--all-tenants is true or false")
			}
			if keep > control.MaxBackupStoreKeep {
				return cli.Usagef("--keep is 0..%d", control.MaxBackupStoreKeep)
			}
			if keep >= 0 {
				k := uint32(keep)
				q.Keep = &k
			}
			if q.AllTenants == nil && q.AddTenants == nil && q.RemoveTenants == nil && q.Keep == nil {
				return cli.Usagef("set needs something to change: --all-tenants, --add-tenant, --remove-tenant or --keep")
			}
			v, err := backupStoresNow(c, g, s, "")
			if err != nil {
				return err
			}
			return backupStoreChange(c, g, s, id, "set "+args[0], control.SetBackupStoreAction, v.Revision, q)
		}),
	}
}

func backupStoreRemoveCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	return &cli.Command{
		Name:  "remove",
		Args:  "NODE/NAME",
		Short: "Remove a backup store no backup uses (system administrator)",
		Long: `A store that still holds backups (any not yet deleted) is refused with
BACKUP_STORE_IN_USE: delete those backups first. Files already in the
directory stay on the node. A node's default store cannot be removed.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("remove needs one store NODE/NAME")
			}
			node, name, err := parseBackupStoreID(args[0])
			if err != nil {
				return err
			}
			if name == control.DefaultBackupStore {
				return cli.Usagef("a node's default store cannot be removed; limit it with: sfcli backup-store set %s --all-tenants=false", args[0])
			}
			v, err := backupStoresNow(c, g, s, "")
			if err != nil {
				return err
			}
			return backupStoreChange(c, g, s, id, "remove "+args[0], control.RemoveBackupStoreAction, v.Revision, control.BackupStoreSelection{Node: node, Name: name})
		}),
	}
}
