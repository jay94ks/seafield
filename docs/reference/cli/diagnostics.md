<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli diagnostics

## sfcli diagnostics

```text
Usage: sfcli diagnostics COMMAND [options]

Show or change who may read nodes' diagnostic records (system administrator)

Commands:
  grants  List accounts and the nodes whose diagnostics they may read
  grant   Let an account read the diagnostics of nodes
  revoke  Stop an account reading the diagnostics of nodes

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli diagnostics COMMAND --help' for more about a command.
```

## sfcli diagnostics grants

```text
Usage: sfcli diagnostics grants [options]

List accounts and the nodes whose diagnostics they may read
```

## sfcli diagnostics grant

```text
Usage: sfcli diagnostics grant USER (--node NODE... | --all) [options]

Let an account read the diagnostics of nodes

Options:
  --all        every node, also ones added later
  --id ID      operation ID (default: a new one)
  --node name  node name; repeat for more
```

## sfcli diagnostics revoke

```text
Usage: sfcli diagnostics revoke USER (--node NODE... | --all) [options]

Stop an account reading the diagnostics of nodes

Options:
  --all        every node, also ones added later
  --id ID      operation ID (default: a new one)
  --node name  node name; repeat for more
```
