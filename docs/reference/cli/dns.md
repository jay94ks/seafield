<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli dns

## sfcli dns

```text
Usage: sfcli dns COMMAND [options]

Show how the upstream DNS servers answer the apps' containers

Commands:
  status    Show each upstream DNS server's state per node
  failures  List upstream DNS failures, newest first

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
