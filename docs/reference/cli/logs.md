<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli logs

## sfcli logs

```text
Usage: sfcli logs [NAME] [options]

Prints the last 200 lines. -f keeps printing new lines until Ctrl-C.

Pick the target with options:
  --app APP --container CONTAINER [--instance TASK]   a container of an app
  --standalone NAME                                   a standalone
  --node NODE NAME                                    a cluster app (such as web) on a node
  --node NODE --container CONTAINER                   any stored container log on a node
  --node NODE --sfcd [--sub NAME,...] [--level L]     that node's own sfcd log (memory only)

--container alone never picks a container of an app. --node needs a
system administrator and reads what that node keeps, so a container that
is already gone can still be read.

--sfcd needs that node's diagnostics-read grant (sfcli diagnostics
grant), a system administrator too. It prints what sfcd keeps in memory,
debug lines included when node.yaml diagnostics turns them on; --level
debug shows them (default info). --sub picks features, such as network
or raft (an unknown name lists them).

Options:
  --app APP              the APP (with --container)
  --container CONTAINER  the CONTAINER (with --app or --node)
  --cursor CURSOR        continue from this CURSOR
  -f                     follow new lines
  --instance TASK        one TASK of a container with several (with --app)
  --level LEVEL          lowest LEVEL: debug, info, warn or error (with --sfcd; default info)
  --max-bytes N          print at most N bytes
  --node NODE            the node NODE that keeps the log
  --sfcd                 the node's own sfcd log (with --node)
  --since time           from this RFC3339 time
  --standalone NAME      the standalone NAME
  --stderr               only standard error
  --stdout               only standard output
  --sub NAME[,NAME]      only these features, NAME[,NAME] (with --sfcd); repeat for more
  --tail N               last N lines (at most 10000)
  --timestamps           show timestamps
  --until time           up to this RFC3339 time

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation
```
