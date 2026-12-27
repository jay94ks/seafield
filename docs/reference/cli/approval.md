<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli approval

## sfcli approval

```text
Usage: sfcli approval COMMAND [options]

Approvals waiting on someone: route hosts under cluster domains, routes and
bridges between tenants, CD candidates and the Secret Group approvals a CD
deployment needs. An item is named KIND/ID, as list prints it.

Commands:
  list     List approvals: by default the pending ones you can decide
  show     Show one approval
  approve  Approve one approval
  deny     Deny one approval

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli approval COMMAND --help' for more about a command.
```

## sfcli approval list

```text
Usage: sfcli approval list [options]

Without --tenant: the cluster's items (system administrators) and the
context's tenant. --all also lists items someone else decides.

Options:
  --all          also list items you cannot decide
  --kind KIND    only this KIND (repeat): cd-candidate, ingress-host, network-route, node-key, secret-group, virtual-bridge
  --state STATE  only this STATE (repeat, default pending): pending, approved, denied, expired, withdrawn, revoked, superseded
```

## sfcli approval show

```text
Usage: sfcli approval show KIND/ID [options]

Show one approval
```

## sfcli approval approve

```text
Usage: sfcli approval approve KIND/ID [options]

Approve one approval. It sends the same change as the feature's own command, at the item's
revision. A Secret Group item asks each Group's password once.

Options:
  --group-password-fd REALM/GROUP=FD  for a secret-group item, for scripts: read the password of REALM/GROUP=FD from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id ID                             operation ID (default: a new one)
```

## sfcli approval deny

```text
Usage: sfcli approval deny KIND/ID [options]

Deny one approval. It sends the same change as the feature's own command, at the item's
revision. A Secret Group item asks each Group's password once.

Options:
  --id ID  operation ID (default: a new one)
```
