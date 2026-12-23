<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli events

## sfcli events

```text
Usage: sfcli events [options]

Shows the newest diagnostic events of the tenant (--limit of them, 100 by
default), oldest first within the list; a line says how many older ones are
not shown. --oldest starts from the oldest event instead, and --since
continues after a cursor. With --all a system administrator sees cluster
and every tenant's events. -f keeps reading new events until Ctrl-C.

An empty list does not prove that everything is healthy, and INCOMPLETE
means a gap in collection was seen. Event kinds and retention are in
docs/reference/events.md.

Options:
  --all           cluster and all tenants' events (system administrator)
  --app app       only events of this app
  -f              keep reading new events
  --kind kind     only events of this kind, such as node-cordoned
  --limit int     show at most this many events (without -f) (default 100)
  --node node     only events of this node
  --oldest        start from the oldest event, not the newest (without -f and --since)
  --since cursor  start after this cursor (from -o json output)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation
```
