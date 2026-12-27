<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli tenant

## sfcli tenant

```text
Usage: sfcli tenant COMMAND [options]

Manage tenants, their members, nodes and limits

Commands:
  list       List the tenants you belong to
  show       Show a tenant's nodes and members
  status     Show a tenant's record and, while it is being deleted, what remains (system administrator)
  create     Create a tenant (system administrator)
  set        Set the nodes a tenant may use (system administrator)
  delete     Delete a tenant once nothing of it is left (system administrator)
  members    List a tenant's members and their roles
  member     Add, change or remove one member of a tenant
  resources  List a tenant's limits, networks and routes (--all: every tenant)
  quota      Show or limit what a tenant may use on a node
  trust      List and change the image sources a tenant trusts

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli tenant COMMAND --help' for more about a command.
```

## sfcli tenant list

```text
Usage: sfcli tenant list [options]

List the tenants you belong to
```

## sfcli tenant show

```text
Usage: sfcli tenant show TENANT [options]

Show a tenant's nodes and members
```

## sfcli tenant status

```text
Usage: sfcli tenant status TENANT [options]

Show a tenant's record and, while it is being deleted, what remains (system administrator)
```

## sfcli tenant create

```text
Usage: sfcli tenant create TENANT [options]

Create a tenant (system administrator)

Options:
  --id ID         operation ID (default: a new one)
  --nodes string  nodes the tenant may use, separated by commas
```

## sfcli tenant set

```text
Usage: sfcli tenant set TENANT --nodes NODE,... [options]

Set the nodes a tenant may use (system administrator)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the tenant is still at this revision
  --nodes string          nodes the tenant may use, separated by commas; empty for none
```

## sfcli tenant delete

```text
Usage: sfcli tenant delete TENANT [options]

Delete a tenant. New work in the tenant stops at once. The tenant is
removed when everything it owns (apps, networks, registries, volumes and
backups) has been removed and its nodes have reported it closed; until
then the command lists what remains and waits. Nothing is deleted for you:
remove the remaining resources with their own commands. With --no-wait, or
when interrupted, run 'sfcli op resume ID' later to finish.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  start only if the tenant is still at this revision
  --no-wait               start the deletion and return without waiting
```

## sfcli tenant members

```text
Usage: sfcli tenant members TENANT [options]

List a tenant's members and their roles
```

## sfcli tenant member

```text
Usage: sfcli tenant member COMMAND [options]

Add, change or remove one member of a tenant

Commands:
  set     Add a member or change their role
  remove  Remove a member from the tenant

Run 'sfcli tenant member COMMAND --help' for more about a command.
```

## sfcli tenant member set

```text
Usage: sfcli tenant member set TENANT USER --role manager|viewer [options]

Add a member or change their role

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the membership is still at this revision (0: new)
  --role role             role: manager (may change the tenant) or viewer (read only)
```

## sfcli tenant member remove

```text
Usage: sfcli tenant member remove TENANT USER [options]

Remove a member from the tenant

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the membership is still at this revision (0: new)
```

## sfcli tenant resources

```text
Usage: sfcli tenant resources [TENANT] [options]

List a tenant's limits, networks and routes (--all: every tenant)

Options:
  --all  every tenant and the node-wide limits (system administrator)
```

## sfcli tenant quota

```text
Usage: sfcli tenant quota COMMAND [options]

Show or limit what a tenant may use on a node

Commands:
  show  Show a tenant's limit, reserved use and what is left on each node
  set   Set a tenant's CPU and memory limit on a node (system administrator)

Run 'sfcli tenant quota COMMAND --help' for more about a command.
```

## sfcli tenant quota show

```text
Usage: sfcli tenant quota show [TENANT] [options]

Show a tenant's limit, reserved use and what is left on each node
```

## sfcli tenant quota set

```text
Usage: sfcli tenant quota set TENANT NODE --cpu N --memory SIZE [--consumers N] [--packet-queue N --packet-queue-bytes SIZE] [options]

Set a tenant's CPU and memory limit on a node (system administrator)

Options:
  --consumers int            containers that may join a managed network or DNS (default: keep, or the node's for a new limit)
  --cpu float                CPU cores (decimals allowed)
  --id ID                    operation ID (default: a new one)
  --if-revision revision     change only if the limit is still at this revision (0: new)
  --memory size              memory size, such as 4GiB (default 0B)
  --packet-queue int         packets queued per TUN network (default: keep, or the node's for a new limit)
  --packet-queue-bytes size  size queued per TUN network (default: keep, or the node's for a new limit) (default 0B)
```

## sfcli tenant trust

```text
Usage: sfcli tenant trust COMMAND [options]

A rule is REGISTRY/REPOSITORY, REGISTRY/** for every repository of a
registry, or REGISTRY/PREFIX/** for every repository under the path PREFIX
(vt/** matches vt/a and vt/a/b, not vtx/a). Apps of the tenant may only use
images that match a rule. A PREFIX/** rule needs image-trust-prefix-v1 on
every member.

Commands:
  list    List the image sources a tenant trusts
  add     Trust an image source for a tenant
  remove  Stop trusting an image source for a tenant

Run 'sfcli tenant trust COMMAND --help' for more about a command.
```

## sfcli tenant trust list

```text
Usage: sfcli tenant trust list TENANT [options]

List the image sources a tenant trusts
```

## sfcli tenant trust add

```text
Usage: sfcli tenant trust add TENANT REGISTRY/REPOSITORY [options]

Trust an image source for a tenant

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the tenant is still at this revision
```

## sfcli tenant trust remove

```text
Usage: sfcli tenant trust remove TENANT REGISTRY/REPOSITORY [options]

Stop trusting an image source for a tenant

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the tenant is still at this revision
```
