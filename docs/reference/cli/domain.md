<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli domain

## sfcli domain

```text
Usage: sfcli domain COMMAND [options]

A registered domain is a domain point of the ingress tree: it covers its
name and every name below it, and certificates are linked only to hosts
inside one. A domain is owned by one tenant or is cluster-level (no owner).
System administrators add and remove domains with sfcli ingress domain; a
tenant user can list the tenant's own domains with --tenant.

Commands:
  list            List registered domains (--tenant T: only the domains T owns)
  requests        Tenant route hosts under cluster-level domains, and their approval
  certificates    Certificates linked to a tenant's hosts (--tenant T)
  acme-responder  Show or set where ingress forwards ACME HTTP-01 challenges

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli domain COMMAND --help' for more about a command.
```

## sfcli domain list

```text
Usage: sfcli domain list [options]

List registered domains (--tenant T: only the domains T owns)
```

## sfcli domain requests

```text
Usage: sfcli domain requests COMMAND [options]

A tenant may ask for a host under a cluster-level domain; it is a Pending
host point of the ingress tree until a cluster manager approves it
(domain-approve) or rejects it (domain-reject).

Commands:
  list  List host requests (--tenant T: that tenant's only)

Run 'sfcli domain requests COMMAND --help' for more about a command.
```

## sfcli domain requests list

```text
Usage: sfcli domain requests list [options]

List host requests (--tenant T: that tenant's only)
```

## sfcli domain certificates

```text
Usage: sfcli domain certificates [options]

Certificates linked to a tenant's hosts (--tenant T)
```

## sfcli domain acme-responder

```text
Usage: sfcli domain acme-responder COMMAND [options]

Ingress forwards /.well-known/acme-challenge/ of registered-domain hosts on
its plain HTTP listeners to this IP:port (the web app's ACME responder).
Without one that path answers 404. sfc-web sets it itself when it starts.

Commands:
  show   Show the responder address
  set    Set the responder IP:port
  clear  Clear the responder; the challenge path answers 404

Run 'sfcli domain acme-responder COMMAND --help' for more about a command.
```

## sfcli domain acme-responder show

```text
Usage: sfcli domain acme-responder show [options]

Show the responder address
```

## sfcli domain acme-responder set

```text
Usage: sfcli domain acme-responder set IP:PORT [options]

Set the responder IP:port

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the certificate store is still at this revision
```

## sfcli domain acme-responder clear

```text
Usage: sfcli domain acme-responder clear [options]

Clear the responder; the challenge path answers 404

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the certificate store is still at this revision
```
