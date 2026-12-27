<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli route

## sfcli route

```text
Usage: sfcli route COMMAND [options]

Connect networks of two tenants (both must approve)

Commands:
  list       List routes into and out of the tenant
  endpoints  List the networks of a tenant that a route can reach
  propose    Propose a route from your network to another tenant's
  approve    Approve a route for your tenant's side
  withdraw   Withdraw your tenant's approval and close the route

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli route COMMAND --help' for more about a command.
```

## sfcli route list

```text
Usage: sfcli route list [options]

List routes into and out of the tenant
```

## sfcli route endpoints

```text
Usage: sfcli route endpoints TENANT [options]

List the networks of a tenant that a route can reach
```

## sfcli route propose

```text
Usage: sfcli route propose NAME --from TENANT/NETWORK@NODE --to TENANT/NETWORK@NODE --tcp PORTS [options]

Propose a route named NAME. --from is your tenant's network member and
--to the other tenant's ('sfcli route endpoints TENANT' lists them). Add
':POOL' when a member has more than one address pool. The route opens once
both tenants have approved it with 'sfcli route approve'.

Options:
  --from TENANT/NETWORK@NODE  source TENANT/NETWORK@NODE
  --id ID                     operation ID (default: a new one)
  --if-revision revision      change only if the networks are still at this revision
  --tcp ports                 TCP ports, such as 3306 or 8000-8100
  --to TENANT/NETWORK@NODE    destination TENANT/NETWORK@NODE
  --udp ports                 UDP ports
```

## sfcli route approve

```text
Usage: sfcli route approve NAME [options]

Approve a route for your tenant's side

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the route is still at this revision
  --source tenant         the route's source tenant, when two routes share NAME
```

## sfcli route withdraw

```text
Usage: sfcli route withdraw NAME [options]

Withdraw your tenant's approval and close the route

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the route is still at this revision
  --source tenant         the route's source tenant, when two routes share NAME
```
