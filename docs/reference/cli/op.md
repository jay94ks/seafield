<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli op

## sfcli op

```text
Usage: sfcli op COMMAND [options]

Every change gets an operation ID before it is sent. If a command is
interrupted or its reply is lost, 'sfcli op show ID' asks the server what
happened with that same ID, and 'sfcli op resume ID' sends the same saved
request again. A new command is never needed to finish an old one.

Commands:
  list    List operations sent from this computer, newest first
  show    Ask the server what became of an operation
  resume  Send the same saved request again and follow it
  prune   Forget finished operations

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli op COMMAND --help' for more about a command.
```

## sfcli op list

```text
Usage: sfcli op list [options]

Operations still sending or running are first checked with the server (the
newest 16, a few seconds each) so a settled one is not shown as unfinished
just because the command that sent it was interrupted. One that cannot be
checked (the server is not reached, the login has expired) keeps its saved
state, which is marked "(not checked)" with the reason said once on stderr and
in the "unchecked" field of -o json.

The list is what was sent from this computer, not a list from the cluster.
With --tenant, only the operations sent for that tenant are shown; operations
saved without a tenant (cluster-wide ones) are left out and counted on stderr.

Options:
  --local  do not ask the server; show the saved states
```

## sfcli op show

```text
Usage: sfcli op show ID [options]

Ask the server what became of an operation
```

## sfcli op resume

```text
Usage: sfcli op resume ID [options]

Send the same saved request again and follow it
```

## sfcli op prune

```text
Usage: sfcli op prune [options]

Removes finished (done or failed) operations from this computer's list. Operations still sending or running are kept.

Options:
  --dry-run              only print what would be removed
  --older-than duration  only operations finished at least this long ago, such as 168h
```
