<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli standalone

## sfcli standalone

```text
Usage: sfcli standalone COMMAND [options]

A standalone is one container from an app.yaml with one service. It belongs
to the tenant, not to an app, and CD never touches it. A temporary one
(the default) is removed when its time runs out (1h unless --ttl says
otherwise, at most 24h from creation) or after nobody has been attached for
--grace; 'keep' makes it permanent.

Commands:
  run         Start a standalone from an app.yaml with one service
  list        List the tenant's standalones
  show        Show one standalone with its app.yaml
  stop        Stop a standalone's container (it is kept)
  start       Start a stopped standalone's container
  restart     Restart a standalone's container in place
  remove      Remove a standalone and its container
  keep        Make a temporary standalone permanent
  extend      Give a temporary standalone more time
  logs        Print a standalone's container logs (same as sfcli logs --standalone)
  top         Show the processes of a standalone's container
  stats       Show a standalone's container resource use
  inspect     Show a standalone's container details and recent lifecycle events
  exec        Run a command in a standalone's container
  attach      Attach to a standalone's main process (a shell with --mode shell)
  clear-logs  Clear a standalone's stored logs
  cd          Follow a Git branch with a kept standalone

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli standalone COMMAND --help' for more about a command.
```

## sfcli standalone run

```text
Usage: sfcli standalone run NAME [options]

Plans FILE on the server, uploads it and starts the container. --dry-run
prints the plan and sends nothing. Groups that must approve are asked for
their password on the terminal, or read from --group-password-fd in
scripts. Running it again with the same --id continues the same start
('sfcli op resume ID' does the same).

Options:
  --dry-run                           only print the plan
  -f FILE                             app.yaml FILE with one service
  --grace long                        temp: remove after nobody is attached for this long (default 10m)
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD (cluster: /GROUP) from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id ID                             operation ID (default: a new one)
  --lifetime string                   temp (default) or fixed
  --mode string                       entrypoint (default) or shell (an interactive shell for attach)
  --node node                         run on this node
  --restart string                    fixed: no, on-failure or always
  --ttl long                          temp: remove after this long (default 1h, at most 24h)
```

## sfcli standalone list

```text
Usage: sfcli standalone list [options]

List the tenant's standalones
```

## sfcli standalone show

```text
Usage: sfcli standalone show NAME [options]

Show one standalone with its app.yaml
```

## sfcli standalone stop

```text
Usage: sfcli standalone stop NAME [options]

Stop a standalone's container (it is kept). The server accepts it and the node does it; 'sfcli op show ID' follows it.

Options:
  --dry-run        only show the plan
  --id ID          operation ID (default: a new one)
  --instance TASK  only this TASK
```

## sfcli standalone start

```text
Usage: sfcli standalone start NAME [options]

Start a stopped standalone's container. The server accepts it and the node does it; 'sfcli op show ID' follows it.

Options:
  --dry-run        only show the plan
  --id ID          operation ID (default: a new one)
  --instance TASK  only this TASK
```

## sfcli standalone restart

```text
Usage: sfcli standalone restart NAME [options]

Restart a standalone's container in place. The server accepts it and the node does it; 'sfcli op show ID' follows it.

Options:
  --dry-run        only show the plan
  --id ID          operation ID (default: a new one)
  --instance TASK  only this TASK
```

## sfcli standalone remove

```text
Usage: sfcli standalone remove NAME [options]

Remove a standalone and its container

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli standalone keep

```text
Usage: sfcli standalone keep NAME [options]

Keeps the same container, writable layer and resources; only the time limit
goes. --name renames it and --restart sets what happens when it exits.

Options:
  --id ID           operation ID (default: a new one)
  --name NAME       new NAME
  --restart string  no, on-failure or always
```

## sfcli standalone extend

```text
Usage: sfcli standalone extend NAME DURATION [options]

The new expiry is DURATION (such as 2h) from when the server signs the
request, never later than 24h after the standalone was created.

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli standalone logs

```text
Usage: sfcli standalone logs NAME [options]

Same as sfcli logs --standalone NAME. Prints the last 200 lines. -f keeps printing new lines until Ctrl-C.

Options:
  --cursor CURSOR  continue from this CURSOR
  -f               follow new lines
  --max-bytes N    print at most N bytes
  --since time     from this RFC3339 time
  --stderr         only standard error
  --stdout         only standard output
  --tail N         last N lines (at most 10000)
  --timestamps     show timestamps
  --until time     up to this RFC3339 time
```

## sfcli standalone top

```text
Usage: sfcli standalone top NAME [options]

Show the processes of a standalone's container

Options:
  --interval DURATION  with --watch, sample every DURATION (default 2s)
  --max-bytes N        print at most N bytes
  --watch              repeat until Ctrl-C
```

## sfcli standalone stats

```text
Usage: sfcli standalone stats NAME [options]

Show a standalone's container resource use

Options:
  --interval DURATION  with --watch, sample every DURATION (default 2s)
  --max-bytes N        print at most N bytes
  --watch              repeat until Ctrl-C
```

## sfcli standalone inspect

```text
Usage: sfcli standalone inspect NAME [options]

Show a standalone's container details and recent lifecycle events

Options:
  --history N    last N lifecycle events (default 20, at most 100)
  --max-bytes N  print at most N bytes
```

## sfcli standalone exec

```text
Usage: sfcli standalone exec NAME -- COMMAND [ARG...] [options]

Runs COMMAND once in the running container. -i passes standard input and
-t gives it a terminal. If the connection drops, the command is not started
again; run exec with the same --id to see what became of it.

Options:
  -i       pass standard input
  --id ID  exec ID (default: a new one)
  -t       allocate a terminal
```

## sfcli standalone attach

```text
Usage: sfcli standalone attach NAME [options]

Connects standard input and output to the container's main process until
Ctrl-C or the process ends. While someone is attached, a temporary
standalone is not removed for being idle.

Options:
  -i       pass standard input
  --id ID  attach ID (default: a new one)
  -t       use a terminal
```

## sfcli standalone clear-logs

```text
Usage: sfcli standalone clear-logs NAME [options]

Clears the logs every node keeps for the standalone. The container keeps running.
Cleared logs cannot be restored. A node that is not reachable keeps its logs; run the command again later for it.
```

## sfcli standalone cd

```text
Usage: sfcli standalone cd COMMAND [options]

A kept standalone (lifetime fixed) whose app.yaml has x-sfc.cd follows that
file in a Git branch, like an app: new commits become candidates, approved
by a person (sync: manual) or deployed when they pass the checks (sync:
auto). The commands are those of 'sfcli cd' with the standalone's name;
overrides and local services are for apps only. Removing the standalone
ends its CD.

Commands:
  show             Show an app's CD policy, candidate and what is running
  sync             Deploy the current candidate now
  approve          Approve the app's candidate commit for deployment
  reject           Reject the app's candidate commit
  pause            Stop following the branch (running containers are kept)
  resume           Follow the branch again
  abandon          Give up a deployment that cannot finish
  replan           Plan the current candidate again against the app as it is now
  history          List the commits CD planned and deployed, newest first
  diff             Show what the candidate changes compared with what is running
  approver-add     Let a tenant member approve or reject this app's candidates
  approver-remove  Take back an approver of this app

Run 'sfcli standalone cd COMMAND --help' for more about a command.
```

## sfcli standalone cd show

```text
Usage: sfcli standalone cd show NAME [options]

Show an app's CD policy, candidate and what is running
```

## sfcli standalone cd sync

```text
Usage: sfcli standalone cd sync NAME [options]

Deploys the app's current candidate commit. The operation ID is also the
deployment operation; follow it with 'sfcli cd show APP'. --recover deploys
the candidate again over a failed or half-finished deployment.

Options:
  --candidate digest      only if the candidate is still this digest (from cd show)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
  --recover               redeploy over a failed deployment
```

## sfcli standalone cd approve

```text
Usage: sfcli standalone cd approve NAME [CANDIDATE] [options]

Approve the app's candidate commit for deployment. CANDIDATE (from cd show) makes sure the approved commit is the one you looked at.

Options:
  --group-password-fd REALM/GROUP=FD  with --secrets, for scripts: read the password of REALM/GROUP=FD from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id ID                             operation ID (default: a new one)
  --if-revision revision              only if the CD record is still at this revision
  --operation operation               with --secrets: the deployment operation (default: the candidate's)
  --secrets                           give the Secret Group approvals the deployment waits for
```

## sfcli standalone cd reject

```text
Usage: sfcli standalone cd reject NAME [CANDIDATE] [options]

Reject the app's candidate commit. CANDIDATE (from cd show) makes sure the approved commit is the one you looked at.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd pause

```text
Usage: sfcli standalone cd pause NAME [options]

Stop following the branch (running containers are kept)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd resume

```text
Usage: sfcli standalone cd resume NAME [options]

Follow the branch again

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd abandon

```text
Usage: sfcli standalone cd abandon NAME [options]

Gives up the app's unfinished CD deployment so a new candidate can be deployed. Containers already replaced stay as they are.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd replan

```text
Usage: sfcli standalone cd replan NAME [options]

Use it when something outside CD changed the app (a volume move was
cancelled, a node left) and the candidate's plan is out of date. Nothing is
deployed; approve or sync the new plan as usual.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd history

```text
Usage: sfcli standalone cd history NAME [options]

List the commits CD planned and deployed, newest first

Options:
  --limit int  show at most this many records (default 50)
```

## sfcli standalone cd diff

```text
Usage: sfcli standalone cd diff NAME [options]

Show what the candidate changes compared with what is running
```

## sfcli standalone cd approver-add

```text
Usage: sfcli standalone cd approver-add NAME USER [options]

Let a tenant member approve or reject this app's candidates

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli standalone cd approver-remove

```text
Usage: sfcli standalone cd approver-remove NAME USER [options]

Take back an approver of this app

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```
