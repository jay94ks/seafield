<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli egress

## sfcli egress

```text
Usage: sfcli egress COMMAND [options]

Show or change where tenant apps may connect out to

Commands:
  show   Show the lists of the cluster, a tenant or an app, and what they let out together
  allow  Add or remove entries a tenant app may connect to
  deny   Add or remove entries no app below may connect to (a deny wins over every allow)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli egress COMMAND --help' for more about a command.
```

## sfcli egress show

```text
Usage: sfcli egress show [options]

Show the lists of the cluster, a tenant or an app, and what they let out together

Options:
  --app A             the app A of --tenant: its app.yaml x-sfc.egress list with the lists above it
  --cluster           the cluster's lists (the default; --tenant T picks a tenant's)
  --cluster-app NAME  the own allow list of cluster app NAME (web or sfc-web); empty, every public address stays open
```

## sfcli egress allow

```text
Usage: sfcli egress allow COMMAND [options]

Add or remove entries a tenant app may connect to

Commands:
  add     An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists
  remove  An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Run 'sfcli egress allow COMMAND --help' for more about a command.
```

## sfcli egress allow add

```text
Usage: sfcli egress allow add ENTRY... [--tenant T | --cluster | --cluster-app NAME] [options]

An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Options:
  --cluster           the cluster's lists (the default; --tenant T picks a tenant's)
  --cluster-app NAME  the own allow list of cluster app NAME (web or sfc-web); empty, every public address stays open
  --id ID             operation ID (default: a new one)
```

## sfcli egress allow remove

```text
Usage: sfcli egress allow remove ENTRY... [--tenant T | --cluster | --cluster-app NAME] [options]

An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Options:
  --cluster           the cluster's lists (the default; --tenant T picks a tenant's)
  --cluster-app NAME  the own allow list of cluster app NAME (web or sfc-web); empty, every public address stays open
  --id ID             operation ID (default: a new one)
```

## sfcli egress deny

```text
Usage: sfcli egress deny COMMAND [options]

Add or remove entries no app below may connect to (a deny wins over every allow)

Commands:
  add     An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists
  remove  An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Run 'sfcli egress deny COMMAND --help' for more about a command.
```

## sfcli egress deny add

```text
Usage: sfcli egress deny add ENTRY... [--tenant T | --cluster | --cluster-app NAME] [options]

An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Options:
  --cluster           the cluster's lists (the default; --tenant T picks a tenant's)
  --cluster-app NAME  the own allow list of cluster app NAME (web or sfc-web); empty, every public address stays open
  --id ID             operation ID (default: a new one)
```

## sfcli egress deny remove

```text
Usage: sfcli egress deny remove ENTRY... [--tenant T | --cluster | --cluster-app NAME] [options]

An address, a range (a.b.c.d/n) or a domain (name or *.name); private ranges only on the cluster lists

Options:
  --cluster           the cluster's lists (the default; --tenant T picks a tenant's)
  --cluster-app NAME  the own allow list of cluster app NAME (web or sfc-web); empty, every public address stays open
  --id ID             operation ID (default: a new one)
```
