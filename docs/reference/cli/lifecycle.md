<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli lifecycle

## sfcli lifecycle

```text
Usage: sfcli lifecycle COMMAND [options]

Lifecycle scripts are JavaScript modules an app's services refer to by name
(x-sfc lifecycle in app.yaml). Each 'script put' stores a new revision;
apps keep the revision they were deployed with.

Commands:
  script  List, show, upload and retire named scripts
  policy  Show or set the tenant's lifecycle policy
  check   Check a script's syntax, without uploading it as a revision

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli lifecycle COMMAND --help' for more about a command.
```

## sfcli lifecycle script

```text
Usage: sfcli lifecycle script COMMAND [options]

List, show, upload and retire named scripts

Commands:
  list    List script revisions
  show    Show a script revision
  put     Upload a new revision of a script
  retire  Stop new apps from using a revision (running apps keep it)
  delete  Delete a retired revision

Run 'sfcli lifecycle script COMMAND --help' for more about a command.
```

## sfcli lifecycle script list

```text
Usage: sfcli lifecycle script list [options]

List script revisions
```

## sfcli lifecycle script show

```text
Usage: sfcli lifecycle script show NAME [options]

Show a script revision

Options:
  --revision revision  this revision (default: the newest active one)
  --source             print the JavaScript source
```

## sfcli lifecycle script put

```text
Usage: sfcli lifecycle script put NAME [options]

Uploads FILE.js as the next revision of script NAME. A server checks its
JavaScript syntax first without running it; errors are printed with line and
column. The script is one ES module whose default export is the check
function; imports are not accepted yet. If the command is cut off, run it
again with the same --id, or 'sfcli op resume ID'.

Options:
  -f file                 the script's JavaScript file
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the script record is still at this revision
```

## sfcli lifecycle script retire

```text
Usage: sfcli lifecycle script retire NAME [options]

Stop new apps from using a revision (running apps keep it)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the script record is still at this revision
  --revision revision     the script revision to retire
```

## sfcli lifecycle script delete

```text
Usage: sfcli lifecycle script delete NAME [options]

Delete a retired revision

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the script record is still at this revision
  --revision revision     the script revision to delete
```

## sfcli lifecycle policy

```text
Usage: sfcli lifecycle policy COMMAND [options]

Show or set the tenant's lifecycle policy

Commands:
  show  Show the tenant's lifecycle policy as lifecycle-policy.yaml
  set   Replace the tenant's lifecycle policy with lifecycle-policy.yaml

Run 'sfcli lifecycle policy COMMAND --help' for more about a command.
```

## sfcli lifecycle policy show

```text
Usage: sfcli lifecycle policy show [options]

Show the tenant's lifecycle policy as lifecycle-policy.yaml
```

## sfcli lifecycle policy set

```text
Usage: sfcli lifecycle policy set [options]

Replace the tenant's lifecycle policy with lifecycle-policy.yaml

Options:
  -f file                 lifecycle-policy.yaml file
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the policy is still at this revision
```

## sfcli lifecycle check

```text
Usage: sfcli lifecycle check FILE.js [options]

A server checks FILE.js with the tenant's policy, without running it, and prints errors with line and column. Nothing is registered.

Options:
  --node node  check on this node (default: the one you are connected to)
```
