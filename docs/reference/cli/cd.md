<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli cd

## sfcli cd

```text
Usage: sfcli cd COMMAND [options]

An app with a CD policy follows one file (app.yaml) in a Git branch. New
commits become candidates; with sync: manual a person approves each one,
with sync: auto it is deployed when it passes the checks. The policy is the
app.yaml x-sfc.cd block: 'sfcli app deploy' with it turns CD on or changes
it, and deploying the app without it turns CD off.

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
  override         Keep a field at your value instead of the one in Git
  release          Let Git decide a field again
  field            Show one field's value in Git, what runs now and any override
  put-local        Add services that run next to the Git file (replaces earlier ones)
  clear-local      Remove the services added with put-local at the next sync
  approver-add     Let a tenant member approve or reject this app's candidates
  approver-remove  Take back an approver of this app

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli cd COMMAND --help' for more about a command.
```

## sfcli cd show

```text
Usage: sfcli cd show APP [options]

Show an app's CD policy, candidate and what is running
```

## sfcli cd sync

```text
Usage: sfcli cd sync APP [options]

Deploys the app's current candidate commit. The operation ID is also the
deployment operation; follow it with 'sfcli cd show APP'. --recover deploys
the candidate again over a failed or half-finished deployment.

Options:
  --candidate digest      only if the candidate is still this digest (from cd show)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
  --recover               redeploy over a failed deployment
```

## sfcli cd approve

```text
Usage: sfcli cd approve APP [CANDIDATE] [options]

Approve the app's candidate commit for deployment. CANDIDATE (from cd show) makes sure the approved commit is the one you looked at.

Options:
  --group-password-fd REALM/GROUP=FD  with --secrets, for scripts: read the password of REALM/GROUP=FD from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id ID                             operation ID (default: a new one)
  --if-revision revision              only if the CD record is still at this revision
  --operation operation               with --secrets: the deployment operation (default: the candidate's)
  --secrets                           give the Secret Group approvals the deployment waits for
```

## sfcli cd reject

```text
Usage: sfcli cd reject APP [CANDIDATE] [options]

Reject the app's candidate commit. CANDIDATE (from cd show) makes sure the approved commit is the one you looked at.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd pause

```text
Usage: sfcli cd pause APP [options]

Stop following the branch (running containers are kept)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd resume

```text
Usage: sfcli cd resume APP [options]

Follow the branch again

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd abandon

```text
Usage: sfcli cd abandon APP [options]

Gives up the app's unfinished CD deployment so a new candidate can be deployed. Containers already replaced stay as they are.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd replan

```text
Usage: sfcli cd replan APP [options]

Use it when something outside CD changed the app (a volume move was
cancelled, a node left) and the candidate's plan is out of date. Nothing is
deployed; approve or sync the new plan as usual.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd history

```text
Usage: sfcli cd history APP [options]

List the commits CD planned and deployed, newest first

Options:
  --limit int  show at most this many records (default 50)
```

## sfcli cd diff

```text
Usage: sfcli cd diff APP [options]

Show what the candidate changes compared with what is running
```

## sfcli cd override

```text
Usage: sfcli cd override APP FIELD VALUE [options]

Sets FIELD (services/SERVICE/FIELD[/KEY], such as services/web/environment/LOG_LEVEL)
to VALUE until 'sfcli cd release'. VALUE is JSON; a word that is not JSON is
taken as a string.

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli cd release

```text
Usage: sfcli cd release APP FIELD [options]

Let Git decide a field again

Options:
  --id ID  operation ID (default: a new one)
```

## sfcli cd field

```text
Usage: sfcli cd field APP FIELD [options]

Show one field's value in Git, what runs now and any override
```

## sfcli cd put-local

```text
Usage: sfcli cd put-local APP [options]

Add services that run next to the Git file (replaces earlier ones). The change becomes part of the next candidate;
'sfcli cd sync' or approve starts it. Running containers are not touched before then.

Options:
  -f file                 app.yaml-style file with only the added services
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd clear-local

```text
Usage: sfcli cd clear-local APP [options]

Remove the services added with put-local at the next sync. The change becomes part of the next candidate;
'sfcli cd sync' or approve starts it. Running containers are not touched before then.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd approver-add

```text
Usage: sfcli cd approver-add APP USER [options]

Let a tenant member approve or reject this app's candidates

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```

## sfcli cd approver-remove

```text
Usage: sfcli cd approver-remove APP USER [options]

Take back an approver of this app

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  only if the CD record is still at this revision
```
