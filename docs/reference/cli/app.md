<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli app

## sfcli app

```text
Usage: sfcli app COMMAND [options]

An app is one app.yaml (Compose file with x-sfc settings) deployed in a
tenant. FILE defaults to app.yaml (or compose.yaml) in this directory.

Commands:
  list        List the apps of the tenant
  show        Show one app's deployment, health and CD state
  check       Check app.yaml without sending it
  diff        Show what deploying app.yaml would change
  deploy      Deploy app.yaml (create or update the app) and wait until it is healthy
  up          Start apps that are down, from the file the cluster keeps
  down        Take an app down: stop and remove its containers
  delete      Delete the record of an app that is down
  archive     Archive every volume of a taken-down app
  resend      Send a deploy step again after its send was left unknown
  history     List the app's deployed versions, newest first
  source      Print the app.yaml the server keeps for a version
  logs        Print a container's logs (same as sfcli logs --app --container)
  exec        Run a command in a service's container
  restart     Restart a service's containers
  clear-logs  Clear the stored logs of an app or one of its services
  top         Show the processes of a service's container
  stats       Show a service's container resource use
  inspect     Show a service's container details and recent lifecycle events

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli app COMMAND --help' for more about a command.
```

## sfcli app list

```text
Usage: sfcli app list [options]

List the apps of the tenant
```

## sfcli app show

```text
Usage: sfcli app show APP [options]

Show one app's deployment, health and CD state

Options:
  --operation  also show why the current operation waits, failed or is unknown (steps and their results)
```

## sfcli app check

```text
Usage: sfcli app check [options]

Parses the file as the server would, so it only checks the syntax and the
values. It does not ask whether the nodes have room for the app: 'sfcli app diff'
plans the file against the cluster and says so (NODE_CAPACITY and so on).
With -o json or yaml it prints the normalized app.

Options:
  -f FILE  app FILE
```

## sfcli app diff

```text
Usage: sfcli app diff [options]

Asks the server to plan the file and lists the changes. --save PLAN also
keeps the frozen plan, which 'app deploy --plan PLAN' deploys exactly.

Options:
  -f FILE        app FILE
  --prune        also remove the services that are no longer in the file; volumes and their data stay
  --replace-all  when the change cannot be rolled node by node, stop every affected task at once and start the new ones (the app is down meanwhile)
  --save PLAN    save the plan to PLAN for deploy --plan
```

## sfcli app deploy

```text
Usage: sfcli app deploy [options]

Plans the file on the server, uploads it and starts the deployment, then
waits until every service is healthy. --plan PLAN deploys a plan saved by
'app diff --save'. Groups that must approve are asked for their password on
the terminal, or read from --group-password-fd in scripts. If the command
stops part way, 'sfcli op resume ID' continues the same deployment.

Options:
  -f FILE                             app FILE
  --force                             without a terminal, turn CD off when the file has no x-sfc.cd
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD (cluster: /GROUP) from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id ID                             operation ID (default: a new one)
  --no-wait                           return once the server accepts the change; check later with 'sfcli op show ID'
  --plan PLAN                         deploy this saved PLAN instead of a file
  --prune                             also remove the services that are no longer in the file; volumes and their data stay
  --replace-all                       when the change cannot be rolled node by node, stop every affected task at once and start the new ones (the app is down meanwhile)
  --wait-timeout duration             stop waiting after this long (the change goes on) (default 15m0s)
```

## sfcli app up

```text
Usage: sfcli app up APP... [options]

Deploys each APP from the latest file the cluster keeps for it, in the order
given. An app that runs or is being deployed is left as it is, so the command
can be run again after a failure; a failed or cancelled deployment is started
again, and an app that is still going down is an error. Services that name no server go to --node, or to the
default server recorded when the app was imported. Services and fields that an
imported app without continuous delivery kept over its file are applied with it.

Options:
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD (cluster: /GROUP) from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --no-wait                           return once the server accepts the change; check later with 'sfcli op show ID'
  --node SERVER                       SERVER for services that name none
  --wait-timeout duration             stop waiting after this long (the change goes on) (default 15m0s)
```

## sfcli app down

```text
Usage: sfcli app down APP [options]

Volumes and secrets stay as their own settings say. The app's history is
kept until the node rotates it. Waits until every container is removed.

Options:
  --id ID                  operation ID (default: a new one)
  --no-wait                return once the server accepts the change; check later with 'sfcli op show ID'
  --wait-timeout duration  stop waiting after this long (the change goes on) (default 15m0s)
```

## sfcli app delete

```text
Usage: sfcli app delete APP [options]

Removes the record of an app that is already down: its history, versions and CD
policy. The name can be used for a new app right away. Volumes, networks,
secrets and routes that another app names are never touched; only this app's own
record of them goes.

The delete is refused, and nothing is written, while the app is not down, has an
open execution, retirement, upload or CD sync, or owns a volume. Each reason
names the command that clears it. --dry-run shows the reasons and what would go.

--with-volumes first deletes the volumes the app owns (their data is lost), then
the record. It asks you to type the app name; a script passes it as --confirm.

Options:
  --confirm name          the app name, to answer the --with-volumes question without a terminal
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
  --with-volumes          also delete the volumes the app owns (their data is lost)
```

## sfcli app archive

```text
Usage: sfcli app archive APP [options]

Runs 'sfcli volume archive' for each of the app's ready volumes: packs and
seals them on their nodes and empties them. Volumes already archived
are skipped. --max-size, when given, applies to each volume; otherwise
each volume's own size is used. Bring them back with
'sfcli volume unarchive APP/VOLUME', then 'sfcli app deploy'.

Options:
  --dry-run           only show what would change
  --max-entries uint  most files and directories to pack (1..100000) (default 100000)
  --max-size value    most bytes to pack, such as 10GiB (default: the volume's size) (default 0B)
  --name name         archive name for every volume (default: DATE-TIME)
  --no-compress       keep the package uncompressed (it is still sealed)
  --no-wait           return once the server accepts each change
  --store string      storage root on the volume's node to keep the package in (default: the node's archive default, else its default root)
```

## sfcli app resend

```text
Usage: sfcli app resend APP [STEP] [options]

When a deploy shows "unknown", one of its steps was sent but the server could not tell whether it arrived.
resend sends the same step once more. A step that did arrive is not applied twice.
With one unknown step STEP may be left out; 'sfcli app show APP' and 'sfcli op show' list them.

Options:
  --id ID  change ID (default: a new one)
```

## sfcli app history

```text
Usage: sfcli app history APP [options]

List the app's deployed versions, newest first

Options:
  --after CURSOR  continue after this CURSOR from the last page
```

## sfcli app source

```text
Usage: sfcli app source APP [options]

Prints the exact file of the latest version, or of --revision N (see 'app history').

Options:
  --revision N      version N (default: the latest)
  --section string  source (default), local-services, overlays, or pending-local (local services waiting for the next sync)
```

## sfcli app logs

```text
Usage: sfcli app logs APP CONTAINER [options]

Same as sfcli logs --app APP --container CONTAINER. Prints the last 200 lines. -f keeps printing new lines until Ctrl-C.

Options:
  --cursor CURSOR  continue from this CURSOR
  -f               follow new lines
  --instance TASK  one TASK of a container with several
  --max-bytes N    print at most N bytes
  --since time     from this RFC3339 time
  --stderr         only standard error
  --stdout         only standard output
  --tail N         last N lines (at most 10000)
  --timestamps     show timestamps
  --until time     up to this RFC3339 time
```

## sfcli app exec

```text
Usage: sfcli app exec APP SERVICE -- COMMAND [ARG...] [options]

Runs COMMAND once in the running container. -i passes standard input and
-t gives it a terminal. If the connection drops, the command is not started
again; run exec with the same --id to see what became of it.

Options:
  -i               pass standard input
  --id ID          exec ID (default: a new one)
  --instance TASK  one TASK of a service with several
  -t               allocate a terminal
```

## sfcli app restart

```text
Usage: sfcli app restart APP SERVICE [options]

Restarts the running containers of SERVICE in place. Logs and the writable layer are kept.

Options:
  --id ID          operation ID (default: a new one)
  --instance TASK  only this TASK of the service
```

## sfcli app clear-logs

```text
Usage: sfcli app clear-logs APP [SERVICE] [options]

Clears the logs every node keeps for APP (or only SERVICE). The containers keep running.
Cleared logs cannot be restored. A node that is not reachable keeps its logs; run the command again later for it.

Options:
  --instance TASK  only this TASK of the service
```

## sfcli app top

```text
Usage: sfcli app top APP SERVICE [options]

Show the processes of a service's container

Options:
  --instance TASK      one TASK of a service with several
  --interval DURATION  with --watch, sample every DURATION (default 2s)
  --max-bytes N        print at most N bytes
  --watch              repeat until Ctrl-C
```

## sfcli app stats

```text
Usage: sfcli app stats APP SERVICE [options]

Show a service's container resource use

Options:
  --instance TASK      one TASK of a service with several
  --interval DURATION  with --watch, sample every DURATION (default 2s)
  --max-bytes N        print at most N bytes
  --watch              repeat until Ctrl-C
```

## sfcli app inspect

```text
Usage: sfcli app inspect APP SERVICE [options]

Show a service's container details and recent lifecycle events

Options:
  --history N      last N lifecycle events (default 20, at most 100)
  --instance TASK  one TASK of a service with several
  --max-bytes N    print at most N bytes
```
