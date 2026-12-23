<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli backup-store

## sfcli backup-store

```text
Usage: sfcli backup-store COMMAND [options]

A backup store is a place Volume backups are kept. In this version every
store is a directory on one node (kind node-path), and a backup goes to a
store on the Volume's own node: sfcli volume backup create --store NAME.
Every node has the store NODE/default, its built-in backup directory.

Commands:
  list    List backup stores (all, or with --usable-by the ones that tenant may use)
  show    Show one backup store (system administrator)
  add     Add a directory on one node as a backup store (system administrator)
  set     Change who may use a backup store and how many backups it keeps (system administrator)
  remove  Remove a backup store no backup uses (system administrator)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli backup-store COMMAND --help' for more about a command.
```

## sfcli backup-store list

```text
Usage: sfcli backup-store list [options]

List backup stores (all, or with --usable-by the ones that tenant may use)

Options:
  --usable-by tenant  list only the stores this tenant may use
```

## sfcli backup-store show

```text
Usage: sfcli backup-store show NODE/NAME [options]

Show one backup store (system administrator)
```

## sfcli backup-store add

```text
Usage: sfcli backup-store add NODE/NAME --path DIR [--all-tenants | --allow-tenant T]... [--keep N] [options]

The node makes DIR (0700) when it first keeps a backup there. DIR may not be
in a system directory, in sfcd's own state, or in or over a storage path of
that node. It never changes afterwards; to move a store, add another one.

Options:
  --all-tenants          every tenant may keep backups here
  --allow-tenant tenant  a tenant that may keep backups here; repeat for more
  --id ID                operation ID (default: a new one)
  --keep uint            backups of one volume to keep; older ones are deleted (0 keeps all)
  --path directory       absolute directory on the node
```

## sfcli backup-store set

```text
Usage: sfcli backup-store set NODE/NAME [--all-tenants=true|false] [--add-tenant T]... [--remove-tenant T]... [--keep N] [options]

Change who may use a backup store and how many backups it keeps (system administrator)

Options:
  --add-tenant tenant     let this tenant keep backups here; repeat for more
  --all-tenants string    true lets every tenant use the store; false limits it to its tenant list
  --id ID                 operation ID (default: a new one)
  --keep int              backups of one volume to keep; older ones are deleted (0 keeps all) (default -1)
  --remove-tenant tenant  stop this tenant from keeping new backups here; repeat for more
```

## sfcli backup-store remove

```text
Usage: sfcli backup-store remove NODE/NAME [options]

A store that still holds backups (any not yet deleted) is refused with
BACKUP_STORE_IN_USE: delete those backups first. Files already in the
directory stay on the node. A node's default store cannot be removed.

Options:
  --id ID  operation ID (default: a new one)
```
