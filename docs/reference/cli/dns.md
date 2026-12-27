<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli dns

## sfcli dns

```text
Usage: sfcli dns COMMAND [options]

Show how the upstream DNS servers answer the apps' containers

Commands:
  status    Show each upstream DNS server's state per node
  failures  List upstream DNS failures, newest first
  records   Show and change the DNS records the cluster keeps for a domain

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli dns COMMAND --help' for more about a command.
```

## sfcli dns status

```text
Usage: sfcli dns status [options]

Shows, per node, each upstream DNS server the containers there asked:
ok, failing (failed queries since its last answer) or not used yet, with the
last answer and failure and the latest answer time. Without --tenant it is
the cluster view (every tenant and the cluster apps; a cluster reader);
--tenant T shows that tenant's apps.

Options:
  --node node  only this node
```

## sfcli dns failures

```text
Usage: sfcli dns failures [options]

Lists the failures the nodes recorded, newest first. A run of the same
failure counts as one row with its count. The queried names are never kept.
Without --tenant it is the cluster view (a cluster reader); --tenant T shows
that tenant's apps, and --app needs it. A page holds --limit rows; the next
page is --after CURSOR (printed at the end, or 'Next' with -o json). The
counts per kind cover every matching row, not only the page.

Options:
  --after cursor           the page after this cursor
  --app app                only this app of --tenant
  --kind kind              only this kind: timeout, refused, servfail, network, egress-cache
  --limit int              rows per page (1..100) (default 50)
  --node node              only this node
  --since time             from this RFC3339 time, or a duration back from now such as 24h
  --until time             up to this RFC3339 time, or a duration back from now
  --upstream address:port  only this upstream address:port
```

## sfcli dns records

```text
Usage: sfcli dns records COMMAND [options]

A domain's records are kept by the cluster: a record is a name and a kind
(host-v4, host-v6, cname, txt or mx) with one or more values. A value is
written by hand (--value) or taken from a node's external addresses (--node,
system administrators). A record is found by its name and kind; "@" is the
domain itself. Records are never typed with an ID.

sfc-web publishes the records to the DNS provider. These commands change what
the cluster keeps; nothing goes out while no provider is connected.

Commands:
  list    List a domain's records (no DOMAIN: the domains that have records)
  set     Create a record, or give an existing one exactly these values
  remove  Remove a record
  slot    Add or remove one value of a record
  clear   Remove the records a domain left behind

Run 'sfcli dns records COMMAND --help' for more about a command.
```

## sfcli dns records list

```text
Usage: sfcli dns records list [DOMAIN] [options]

With a DOMAIN, lists its records with each value as it resolves now (a
value taken from a node shows the node's external addresses). Without one,
lists the domains that have records and how many. IDs show only with -o json.
```

## sfcli dns records set

```text
Usage: sfcli dns records set DOMAIN NAME KIND [options]

Creates the record NAME of KIND in DOMAIN, or replaces the values of the one
that is there: afterwards it has exactly the values given. If a value taken
from a node would be dropped, the command refuses and lists it unless
--replace is given. The same content again changes nothing ("unchanged").
KIND is host-v4, host-v6, cname, txt or mx; NAME @ is the domain itself.
The TTL of a new record is 300 seconds; an existing record keeps its TTL
unless --ttl is given.

--plan checks the change on the server and writes nothing.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the domain's records are still at this revision (default: the one just read)
  --node node             a value taken from this node's external addresses (host-v4 and host-v6; system administrators; repeat for more)
  --plan                  check the change and show the result; write nothing
  --priority value        priority of an mx value, 0 to 65535 (default 10); with slot remove it picks among values that differ only in priority
  --replace               also drop the values taken from nodes that are not given again
  --ttl seconds           time to live in seconds, 5 to 3600
  --value value           a value written by hand (repeat for more)
```

## sfcli dns records remove

```text
Usage: sfcli dns records remove DOMAIN NAME KIND [options]

Remove a record

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the domain's records are still at this revision
  --plan                  check the change and show the result; write nothing
```

## sfcli dns records slot

```text
Usage: sfcli dns records slot COMMAND [options]

Add or remove one value of a record

Commands:
  add     Add one value to an existing record
  remove  Remove one value of a record

Run 'sfcli dns records slot COMMAND --help' for more about a command.
```

## sfcli dns records slot add

```text
Usage: sfcli dns records slot add DOMAIN NAME KIND [options]

Adds the value given by --value or --node to the record NAME of KIND. A value the record already has changes nothing.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the domain's records are still at this revision
  --node node             a value taken from this node's external addresses (host-v4 and host-v6; system administrators; repeat for more)
  --plan                  check the change and show the result; write nothing
  --priority value        priority of an mx value, 0 to 65535 (default 10); with slot remove it picks among values that differ only in priority
  --value value           a value written by hand (repeat for more)
```

## sfcli dns records slot remove

```text
Usage: sfcli dns records slot remove DOMAIN NAME KIND [options]

Removes the value given by --value or --node from the record NAME of KIND. The last value cannot be removed: remove the record instead.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the domain's records are still at this revision
  --node node             a value taken from this node's external addresses (host-v4 and host-v6; system administrators; repeat for more)
  --plan                  check the change and show the result; write nothing
  --priority value        priority of an mx value, 0 to 65535 (default 10); with slot remove it picks among values that differ only in priority
  --value value           a value written by hand (repeat for more)
```

## sfcli dns records clear

```text
Usage: sfcli dns records clear DOMAIN [options]

Removes all the records kept for DOMAIN after the domain was removed or
given to another owner (they are shown, never resolved or published, until
cleared). The cluster refuses it while the records still belong to the
domain: use remove for those. It asks for the domain's name typed again;
--yes answers that.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the domain's records are still at this revision
  --plan                  check the change and show the result; write nothing
  --yes                   do not ask for the domain's name
```
