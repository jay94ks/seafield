<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli cluster

## sfcli cluster

```text
Usage: sfcli cluster COMMAND [options]

Check and maintain the running cluster

Commands:
  status              Show the leader, quorum and each node's replication state (system administrator)
  mesh                Show the links between nodes
  reconnect           Rebuild a broken link between two nodes (system administrator)
  compact             Shrink the replicated log on nodes (system administrator)
  backup              Back up the cluster state and its secrets to a file (system administrator)
  import              Re-register an old cluster's operating data from an export bundle (system administrator)
  import-recipients   Show or close the voters an old cluster's export is sealed to (system administrator)
  cli-policy          Show or set whether nodes' own keys may run management commands (system administrator)
  clock-skew          Show or set how far machines' clocks may differ (system administrator)
  vps-create-timeout  Show or set how long a VPS create may take (system administrator)
  access-policy       Show or set how long access and refresh tokens last
  upgrade             Follow a rolling upgrade

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli cluster COMMAND --help' for more about a command.
```

## sfcli cluster status

```text
Usage: sfcli cluster status [options]

Shows the consensus state as the leader sees it. Check STALE before trusting a row.

LAG is how many log entries the leader has not yet replicated to that
node. APPLIED of another node comes from its last report; when that
report is older than a few seconds, its age is shown next to it, so APPLIED
can trail while LAG is already 0.

With --writes, shows instead what the leader appended to the Raft log in its
current term, by kind. An idle cluster should add nothing.

The connected server forwards the request to the current leader, so the
context does not need the leader's endpoint and a leader change does not
matter. When the leader cannot answer, status shows the connected server's
own view instead and says so; --writes fails, since only the leader counts.

Options:
  --writes  show the leader's Raft writes by kind
```

## sfcli cluster mesh

```text
Usage: sfcli cluster mesh [options]

Shows the links between the nodes the tenant may use, with --all every link (system administrator).

Options:
  --all        every link, not only the tenant's nodes (system administrator)
  --node node  only links of this node
```

## sfcli cluster reconnect

```text
Usage: sfcli cluster reconnect NODE PEER [options]

Rebuilds the link from NODE to PEER when 'sfcli cluster mesh' shows it down. Working links are never touched.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli cluster compact

```text
Usage: sfcli cluster compact [options]

Takes a snapshot and trims the replicated log on the voters (or --nodes),
one node at a time with the current leader last. --minimal keeps only
--retain entries; it never raises the configured retention.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --minimal               keep as few log entries as possible
  --no-wait               return once the server accepts the change
  --nodes nodes           only these nodes, comma separated (default: voters)
  --parallel              compact followers at the same time (leader still last)
  --retain uint           with --minimal, keep at most this many entries (default 1000)
```

## sfcli cluster backup

```text
Usage: sfcli cluster backup COMMAND [options]

Back up the cluster state and its secrets to a file (system administrator)

Commands:
  create  Write a cluster backup file
  verify  Check a cluster backup file without a cluster
  keygen  Make a new backup key file

Run 'sfcli cluster backup COMMAND --help' for more about a command.
```

## sfcli cluster backup create

```text
Usage: sfcli cluster backup create [options]

Asks a voter for the cluster state and the secrets it holds and writes
them to --out, encrypted with the backup key. The backup key never leaves
this computer: the voter seals each secret to a one-time key made for this
backup, and this command encrypts the whole file.

The request is recorded as a cluster-backup operation (who and when). If the
node you are connected to is not a voter, it passes the request to the
leader. Run it from cron or a systemd timer with SFC_NONINTERACTIVE=1,
SFC_WALLET_PASSWORD_FILE and --backup-key-file.

Secret items (certificate keys, ...) are opened by the nodes that hold them
and sealed straight to that one-time key; the ones no node could give are
listed by kind as warnings and in the manifest, so you learn it now and not at
a restore.

Keep the backup key and the file outside the cluster. Anyone with both can
read every certificate key and stored credential of the cluster.

Options:
  --backup-key-file file       backup key file (32 bytes or 64 hex digits, mode 0600)
  --backup-password-file file  read the backup password from this file (mode 0600) instead of the terminal
  --id id                      operation id to use instead of a new one
  --out file                   backup file to write (must not exist)
```

## sfcli cluster backup verify

```text
Usage: sfcli cluster backup verify [options]

Decrypts the whole file and checks the voter's signature, the snapshot's
cluster, digest and contents. It needs no server.

Options:
  --backup-key-file file       backup key file (32 bytes or 64 hex digits, mode 0600)
  --backup-password-file file  read the backup password from this file (mode 0600) instead of the terminal
```

## sfcli cluster backup keygen

```text
Usage: sfcli cluster backup keygen [options]

Writes 32 random bytes as hex to --out with mode 0600. Keep a copy outside the cluster.

Options:
  --out file  key file to write (must not exist)
```

## sfcli cluster import

```text
Usage: sfcli cluster import BUNDLE_DIR [options]

--check reads the bundle and verifies it against its manifest without
contacting any cluster, then prints what it carries per kind and the snapshot
it was taken from. Nothing is written.

--dry-run reads the bundle, then asks this cluster what it has adopted of each
kind and prints, in re-registration order, what an import would adopt and what
it would skip because it is already adopted from the same export. It also
asks every node that holds a volume to be adopted whether the old cluster is
stopped on it (a read-only question), and lists the nodes where the old sfcd
still runs or the old state root is missing or unreadable. It changes
nothing. It stops with an error when an item was adopted from a different
export, or when this cluster holds an adopted item the bundle does not, and
when a node with volumes does not confirm the old cluster is stopped.

A volume is adopted only after its node proves the old cluster is stopped (two
clusters never write one disk). The old state root defaults to /var/lib/sfc and
the old socket to /run/sfc/mgmt.sock; if the migration guide had you move the
old directory aside, name it with --old-root (every node) or --old-root-node
(one node). A path that does not exist is a refusal, never "stopped".

Options:
  --allow-first-bundle      import the bundle of the first import after the switch (it is refused by default: use the last export)
  --check                   verify the bundle and print its contents; contact no cluster
  --dry-run                 print what an import would adopt and skip; change nothing
  --old-root dir            the old cluster's state dir on every node (default /var/lib/sfc)
  --old-root-node NODE=DIR  the old state dir of one node, as NODE=DIR (repeatable)
  --old-socket socket       a local socket of the old daemon (repeatable; default /run/sfc/mgmt.sock)
  --only kinds              adopt or plan only these kinds (comma-separated); the rest are left alone
```

## sfcli cluster import-recipients

```text
Usage: sfcli cluster import-recipients COMMAND [options]

Show or close the voters an old cluster's export is sealed to (system administrator)

Commands:
  show    Open this cluster to an import and write the recipients file to give `cluster export`
  revoke  Close the cluster to an import: no voter opens a box sealed for it

Run 'sfcli cluster import-recipients COMMAND --help' for more about a command.
```

## sfcli cluster import-recipients show

```text
Usage: sfcli cluster import-recipients show [options]

Writes the voters' public seal keys, each with the report the voter signed
when it published the key, to --out, and prints the fingerprint. Give the file
and the fingerprint to sfcli cluster export on the old cluster
(--import-recipients and --import-recipients-fingerprint) and check that the
fingerprint it prints is the same.

The first call opens the cluster to an import (a recorded change); later calls
print the same voters. The exported secrets are sealed once per voter: a voter
opens only its own box, and no key of this cluster opens them all. Close the
import with import-recipients revoke when it is done.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --out file              recipients file to write (must not exist)
```

## sfcli cluster import-recipients revoke

```text
Usage: sfcli cluster import-recipients revoke [options]

Closes the import window. A voter opens a box only while the window of the
epoch it was sealed for is open, so a bundle exported for this window can no
longer be imported. Run it when the import is finished or when the file may
have been seen by someone it should not.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli cluster cli-policy

```text
Usage: sfcli cluster cli-policy [block|allow] [options]

With 'block', management commands signed only by a node's key (sfcli run
as root on the node) are refused, and every change needs a registered
user. 'allow' lifts that. Without an argument, shows the policy.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli cluster clock-skew

```text
Usage: sfcli cluster clock-skew [WINDOW] [options]

Times one machine stamps and another checks (logins, signed changes,
grants, reports) may differ by at most this window; anything beyond it is
refused with a clock skew error that says by how much. The default is 60s.
Change it only for a cluster on an unusual network.

WINDOW is seconds or a duration (90, 90s, 2m), from 5s to 300s. Without it,
shows the window and how far this computer's clock is from the cluster's.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli cluster vps-create-timeout

```text
Usage: sfcli cluster vps-create-timeout [MINUTES|default] [options]

A VPS server that is not running with a public address after this many
minutes (10 unless set) is reported failed and deleted. The same wait holds a
delete of a server whose create reply was lost.

Without an argument, shows the setting.

Options:
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli cluster access-policy

```text
Usage: sfcli cluster access-policy COMMAND [options]

Show or set how long access and refresh tokens last

Commands:
  show  Show the access and refresh token lifetimes
  set   Change the access or refresh token lifetime (system administrator)

Run 'sfcli cluster access-policy COMMAND --help' for more about a command.
```

## sfcli cluster access-policy show

```text
Usage: sfcli cluster access-policy show [options]

Show the access and refresh token lifetimes
```

## sfcli cluster access-policy set

```text
Usage: sfcli cluster access-policy set [--access-token-lifetime D] [--refresh-token-lifetime D] [options]

An access token (from a refresh token or an external token exchange)
lasts --access-token-lifetime, 5m0s to 24h0m0s, default 1h0m0s. A refresh token
lasts --refresh-token-lifetime, 1h0m0s to 720h0m0s, default 24h0m0s, and never less than
an access token. D is seconds or a duration (3600, 90m, 24h), or 'default'.
Only the lifetimes given change. New values apply to tokens issued from
now on; tokens already issued keep their expiry.

Options:
  --access-token-lifetime lifetime   access token lifetime (seconds, a duration or default)
  --id id                            operation id to use instead of a new one
  --if-revision revision             change only if the record is still at this revision
  --refresh-token-lifetime lifetime  refresh token lifetime (seconds, a duration or default)
```

## sfcli cluster upgrade

```text
Usage: sfcli cluster upgrade COMMAND [options]

Follow a rolling upgrade

Commands:
  status  Show each node's version and features, and what the cluster can use (system administrator)

Run 'sfcli cluster upgrade COMMAND --help' for more about a command.
```

## sfcli cluster upgrade status

```text
Usage: sfcli cluster upgrade status [options]

Shows the build version and feature names each node last reported, the
features every node has (the only ones the cluster uses), and what each
node lacks that another one has. Upgrade the nodes that lack something
to let the cluster use it.
```
