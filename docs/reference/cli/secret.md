<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli secret

## sfcli secret

```text
Usage: sfcli secret COMMAND [options]

Each tenant has one Vault tree of groups and secrets; --all works on the
cluster's own tree (system administrator). A secret points at an object in
an external Vault; 'secret put' writes its values there through the
cluster's writer node. A group password lets apps that use the group's
secrets be approved.

Commands:
  list       List the groups and secrets of the Vault tree
  show       Show one group or secret
  init       Create the Vault tree with its root group
  create     Add a secret; its values go to the builtin vault or an external Vault
  group      Groups: create, set the password, order and approval age
  put        Write new values of a secret (builtin vault or external Vault)
  acl        Change who may use a group or secret
  move       Move a group or secret under another group
  revoke     Stop new uses of a group or secret
  retire     Remove a revoked group or secret that nothing uses
  usages     List the apps and services that use a group or secret
  resolve    Show which scope an app's unscoped secret NAME comes from
  purge      Remove every secret of an app's own scope (when the app is deleted)
  write      Value and password writes: list, abandon, clear
  approvals  List the group password approvals of apps
  profile    Writer profiles: which node writes values to the external Vault
  issuer     Nodes that sign group password approvals (system administrator)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli secret COMMAND --help' for more about a command.
```

## sfcli secret list

```text
Usage: sfcli secret list [options]

Lists the whole tree. With --app it lists only the app's own scope.

Options:
  --all      the cluster's Vault tree (system administrator)
  --app app  use the secrets of app's own scope (short names)
```

## sfcli secret show

```text
Usage: sfcli secret show NAME [options]

Show one group or secret

Options:
  --all      the cluster's Vault tree (system administrator)
  --app app  use the secrets of app's own scope (short names)
```

## sfcli secret init

```text
Usage: sfcli secret init ROOT [options]

Create the Vault tree with its root group

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret create

```text
Usage: sfcli secret create NAME [options]

Adds a secret under a group; --key names each value in it. Without
--profile the values go to the tree's one enabled external value profile, or
to the builtin vault (sealed on the cluster's voters) when there is none;
with several external profiles, --profile is needed. A builtin secret takes
no --object.

For an external profile, --object is the full path of the object
inside the Vault mount that the writer profile --profile reaches, and must
start with that profile's prefix in the writer node's node.yaml (for example
values/shop/db under prefix values/shop); --key names each value in it. The
values are written later with 'sfcli secret put'. Only the writer node knows
its prefix: a path outside it makes 'put' end as notapplied, writing nothing.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --app app               use the secrets of app's own scope (short names)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --key name              value name in the object (repeat)
  --object path           path of the object in the external Vault (not for builtin)
  --parent group          the group it goes under (with --app: default the app's scope)
  --profile profile       writer profile that stores its values (default: the only external one, else builtin)
```

## sfcli secret group

```text
Usage: sfcli secret group COMMAND [options]

Groups: create, set the password, order and approval age

Commands:
  create           Add a group
  password         Set the password that approves apps using a group
  reorder          Move one group or secret within its group
  approval-age     Set how long an approval with the group password lasts, such as 720h
  registry-shared  Let every tenant pull images with a cluster group's credentials (cluster vault, --all)

Run 'sfcli secret group COMMAND --help' for more about a command.
```

## sfcli secret group create

```text
Usage: sfcli secret group create NAME [options]

Add a group

Options:
  --all                   the cluster's Vault tree (system administrator)
  --app app               use the secrets of app's own scope (short names)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --parent group          the group it goes under (with --app: default the app's scope)
```

## sfcli secret group password

```text
Usage: sfcli secret group password GROUP [options]

Reads the new password from --password-file, from standard input when it
is not a terminal, or from a hidden prompt (asked twice). Only a verifier
of it is stored. --profile names the writer profile the first time.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --password-file file    read the password from this file
  --profile profile       writer profile for the verifier (first time only)
```

## sfcli secret group reorder

```text
Usage: sfcli secret group reorder GROUP ENTRY [options]

Moves ENTRY right after --after, or to the front of the group without it.
Apps take a value from the first entry that has it. Only the moved entry is
sent; a move that leaves the order as it is is refused.

Options:
  --after entry           the entry to place it after (default: the front)
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret group approval-age

```text
Usage: sfcli secret group approval-age GROUP AGE [options]

Set how long an approval with the group password lasts, such as 720h

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret group registry-shared

```text
Usage: sfcli secret group registry-shared GROUP on|off [options]

Secrets under a registry-shared group serve only as image registry credentials:
only when a cluster-owned external registry chooses them, its reader and every
tenant's image pulls through it may use them without a tenant grant. A
tenant-owned registry naming them is refused, and no app may select them as an
env, file or build input.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret put

```text
Usage: sfcli secret put NAME [KEY...] [options]

Writes the named keys (all keys of the secret when none are named). Each
value comes from --file KEY=PATH, or from standard input when it is not a
terminal and one key is left, or else from a hidden prompt. Values are raw
bytes; nothing is trimmed. The values go to the secret's profile: the
builtin vault on the voters, or the external Vault object, which is
replaced (keys not named are left out of it). Each put makes a new
revision; running apps keep the revision they started with until they are
deployed again.

If the reply is lost, run 'sfcli op resume ID': a value that may have reached
the writer node is never sent again. Running put again with the same --id
continues that write with its original values; the values given then are
not used.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --app app               use the secrets of app's own scope (short names)
  --dry-run               only show what would change
  --file KEY=PATH         read the value of KEY=PATH from a file (repeat)
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret acl

```text
Usage: sfcli secret acl NAME [options]

Adds and removes names; only the change is sent and the other names stay.
Adding a name that is already listed, or removing one that is not, is refused.
A service is written APP/SERVICE.

Options:
  --all                               the cluster's Vault tree (system administrator)
  --allow-service APP/SERVICE         APP/SERVICE that may use it (repeat)
  --allow-user user                   user that may use it (repeat)
  --deny-service APP/SERVICE          APP/SERVICE that may not use it (repeat)
  --deny-user user                    user that may not use it (repeat)
  --dry-run                           only show what would change
  --grant-tenant tenant               with --all, tenant that may use it (repeat)
  --id id                             operation id to use instead of a new one
  --if-revision revision              change only if the record is still at this revision
  --remove-allow-service APP/SERVICE  take APP/SERVICE off the allowed services (repeat)
  --remove-allow-user user            take user off the allowed users (repeat)
  --remove-deny-service APP/SERVICE   take APP/SERVICE off the denied services (repeat)
  --remove-deny-user user             take user off the denied users (repeat)
  --remove-grant-tenant tenant        with --all, take tenant off the granted tenants (repeat)
```

## sfcli secret move

```text
Usage: sfcli secret move NAME [options]

Move a group or secret under another group

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --parent group          the new group
```

## sfcli secret revoke

```text
Usage: sfcli secret revoke NAME [options]

Stop new uses of a group or secret

Options:
  --all                   the cluster's Vault tree (system administrator)
  --app app               use the secrets of app's own scope (short names)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret retire

```text
Usage: sfcli secret retire NAME [options]

Remove a revoked group or secret that nothing uses

Options:
  --all                   the cluster's Vault tree (system administrator)
  --app app               use the secrets of app's own scope (short names)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret usages

```text
Usage: sfcli secret usages NAME [options]

List the apps and services that use a group or secret

Options:
  --all      the cluster's Vault tree (system administrator)
  --app app  use the secrets of app's own scope (short names)
```

## sfcli secret resolve

```text
Usage: sfcli secret resolve NAME [options]

An app that names a secret without app/, tenant/ or cluster/ gets it from
the first scope that has the name: its own app scope, then the tenant, then
the cluster. This shows that choice and the scopes it hides, as planning
makes it. It shows names only, never values.

Options:
  --app app  the app that uses the name
```

## sfcli secret purge

```text
Usage: sfcli secret purge [options]

Revokes and then retires every group and secret of the app's own scope,
the entries before their group, one change at a time. Retiring refuses a
secret a running app still uses, so purge the scope after the app is
deleted. Builtin values go from the voters once nothing uses them; external
Vault objects are not deleted. A new scope for the same app later gets new
IDs, so old approvals never come back.

Options:
  --app app  the app whose scope is removed
  --dry-run  show what would be removed and stop
```

## sfcli secret write

```text
Usage: sfcli secret write COMMAND [options]

Value and password writes: list, abandon, clear

Commands:
  list     List writes and where they stand
  abandon  Give up a write that was not stored
  clear    Forget the finished writes of the tree

Run 'sfcli secret write COMMAND --help' for more about a command.
```

## sfcli secret write list

```text
Usage: sfcli secret write list [options]

List writes and where they stand

Options:
  --all  the cluster's Vault tree (system administrator)
```

## sfcli secret write abandon

```text
Usage: sfcli secret write abandon ID [options]

A write that the writer node may still be storing must settle first ('sfcli op resume ID').

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret write clear

```text
Usage: sfcli secret write clear [options]

Every write must be finished (stored or abandoned). The stored values stay.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret approvals

```text
Usage: sfcli secret approvals [options]

List the group password approvals of apps

Commands:
  revoke  Take back one approval (the approval realm's secret manager)

Options:
  --all      the cluster's Vault tree (system administrator)
  --app app  only this app

Run 'sfcli secret approvals COMMAND --help' for more about a command.
```

## sfcli secret approvals revoke

```text
Usage: sfcli secret approvals revoke ID [options]

Apps that use the approval may not start again with it. Take the ID from 'sfcli secret approvals'.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret profile

```text
Usage: sfcli secret profile COMMAND [options]

Writer profiles: which node writes values to the external Vault

Commands:
  set  Set which node writes through a profile (system administrator)

Run 'sfcli secret profile COMMAND --help' for more about a command.
```

## sfcli secret profile set

```text
Usage: sfcli secret profile set PROFILE [options]

The node needs the profile's external Vault settings in its node.yaml.
--values lets it write secret values, --verifiers group passwords.

Options:
  --all                   the cluster's Vault tree (system administrator)
  --disable               stop writing through this profile
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --node node             the writer node
  --values                writes secret values
  --verifiers             writes group passwords
```

## sfcli secret issuer

```text
Usage: sfcli secret issuer COMMAND [options]

Nodes that sign group password approvals (system administrator)

Commands:
  enable   Let a node sign approvals
  disable  Stop a node signing approvals

Run 'sfcli secret issuer COMMAND --help' for more about a command.
```

## sfcli secret issuer enable

```text
Usage: sfcli secret issuer enable NODE [options]

Let a node sign approvals

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli secret issuer disable

```text
Usage: sfcli secret issuer disable NODE [options]

Stop a node signing approvals

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```
