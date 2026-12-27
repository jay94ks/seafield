<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli volume

## sfcli volume

```text
Usage: sfcli volume COMMAND [options]

Volumes hold app data on one node. An app volume is named APP/VOLUME;
a volume registered on an existing node directory belongs to the tenant
and is named VOLUME.

Commands:
  list        List the tenant's volumes
  show        Show one volume
  usage       Measure how much space a volume uses now
  users       List the services and containers that use a volume
  create      Create an empty volume on a node
  delete      Delete an app volume and its data
  resize      Reserve more space for a volume (system administrator)
  register    Register an existing directory on a node as a tenant volume
  unregister  Stop using a registered directory; its files stay
  backup      Back up volumes and manage their backups
  restore     Restore a backup into a new volume
  move        Move an app volume to another node
  archive     Pack a taken-down app's volume into a sealed file and free its space
  unarchive   Restore an archived volume in place and delete its package
  files       Read and write files inside a volume

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli volume COMMAND --help' for more about a command.
```

## sfcli volume list

```text
Usage: sfcli volume list [options]

List the tenant's volumes

Options:
  --all  every tenant's volumes (system administrator)
```

## sfcli volume show

```text
Usage: sfcli volume show NAME [options]

Show one volume
```

## sfcli volume usage

```text
Usage: sfcli volume usage APP/VOLUME|VOLUME [options]

Asks the node that holds the volume to measure it. The result is a measurement, not a quota. A registered volume has no app: use its name alone.
```

## sfcli volume users

```text
Usage: sfcli volume users NAME [options]

List the services and containers that use a volume
```

## sfcli volume create

```text
Usage: sfcli volume create APP/VOLUME [options]

Creates an empty volume for an app on one node. Data files belong to
--uid and --gid, which must not be root. --size reserves space in the
tenant's budget; it is not a filesystem quota.

Options:
  --dry-run               only show what would change
  --generation number     generation number; raise it to create again after a delete (default 1)
  --gid uint              owner group ID of the data (not 0)
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --mode bits             permission bits of the data directory (default 0750)
  --no-wait               return once the server accepts the change
  --node node             node that holds the data
  --size value            space to reserve, such as 2GiB (default 0B)
  --uid uint              owner user ID of the data (not 0)
```

## sfcli volume delete

```text
Usage: sfcli volume delete APP/VOLUME [options]

Deletes the volume and its data. A volume that is still being created is
cancelled instead. With --retained MOVE only the old copy that a finished
move left on the source node is deleted; the volume stays.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
  --retained move         delete only the old source copy left by this move
```

## sfcli volume resize

```text
Usage: sfcli volume resize APP/VOLUME [options]

Raises the space a volume reserves on its node. The size only grows.
It is a reservation the cluster counts against the node's volume
space, not a filesystem quota.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --size value            new reserved space, such as 20GiB (up to 1TiB) (default 0B)
```

## sfcli volume register

```text
Usage: sfcli volume register VOLUME [options]

Registers an existing directory under a storage root of a node (see
'sfcli node storage') as a volume of the tenant. The files stay where they
are; unregister keeps them too.

--path is either the directory's absolute path under the root, or a path
relative to the tenant's own directory on that root (<root>/tenants/<tenant>/);
the node creates a missing relative directory. Without --path the volume's
own name is used, so 'volume register data --node n --storage hdd' gives
<root>/tenants/<tenant>/data. A relative path needs a cluster whose members
all have the volume-register-paths feature. If the registration stays in Reserved or
Creating, 'sfcli volume unregister VOLUME' (or 'volume delete') cancels it.

Options:
  --dry-run                 only show what would change
  --generation number       volume generation number (default 1)
  --id id                   operation id to use instead of a new one
  --if-revision revision    change only if the record is still at this revision
  --no-wait                 return once the server accepts the change
  --node node               node with the directory
  --path directory          directory under the storage root: absolute, or relative to the tenant's directory (default: the volume name)
  --root-generation number  generation number of that storage root registration (default: its current one)
  --size value              space to reserve, such as 2GiB (default 0B)
  --storage root            storage root ID on that node
```

## sfcli volume unregister

```text
Usage: sfcli volume unregister VOLUME [options]

Stop using a registered directory; its files stay
```

## sfcli volume backup

```text
Usage: sfcli volume backup COMMAND [options]

A backup is a file copy of a volume, kept on the volume's node. It is
not a database dump: stop or quiesce the app first if its files must agree.

Commands:
  create  Back up a volume
  list    List backups, of one volume or of the whole tenant
  show    Show one backup
  cancel  Stop a backup that is still running
  delete  Delete a finished backup
  limits  Show backup space limits and what is used

Run 'sfcli volume backup COMMAND --help' for more about a command.
```

## sfcli volume backup create

```text
Usage: sfcli volume backup create APP/VOLUME [options]

Copies the volume's files into a backup on the same node. --max-size
reserves space for the copy, including archive overhead; the backup fails
if the files do not fit. --store keeps it in another backup store of that
node (sfcli backup-store list --tenant T); the default is NODE/default.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --max-entries uint      most files and directories to copy (1..100000) (default 100000)
  --max-size value        space to reserve for the copy, such as 10GiB (1KiB..1TiB) (default 0B)
  --name name             backup name (default: b-DATE-TIME)
  --no-wait               return once the server accepts the change
  --store NAME            backup store NAME on the volume's node (default: default)
```

## sfcli volume backup list

```text
Usage: sfcli volume backup list [APP/VOLUME] [options]

List backups, of one volume or of the whole tenant
```

## sfcli volume backup show

```text
Usage: sfcli volume backup show APP/VOLUME BACKUP [options]

Show one backup
```

## sfcli volume backup cancel

```text
Usage: sfcli volume backup cancel APP/VOLUME BACKUP [options]

Stop a backup that is still running

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli volume backup delete

```text
Usage: sfcli volume backup delete APP/VOLUME BACKUP [options]

Delete a finished backup

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli volume backup limits

```text
Usage: sfcli volume backup limits [options]

Show backup space limits and what is used

Commands:
  set  Set the backup space of one node (system administrator)

Options:
  --all        cluster-wide limits (system administrator)
  --node node  only this node

Run 'sfcli volume backup limits COMMAND --help' for more about a command.
```

## sfcli volume backup limits set

```text
Usage: sfcli volume backup limits set [options]

Sets how much backup space the tenant (or, with --all, the whole cluster)
may reserve on the node given with --node. Options left out keep their current value.
--volume-size and --volumes also limit the space new volumes reserve on
that node. A tenant without its own volume limit shares the node-wide one
(set with --all); --no-volume-limit removes a tenant's own. The node-wide
volume limit cannot be removed once set, only changed.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --max-backups backups   number of backups kept
  --max-size value        backup space, such as 100GiB (default 0B)
  --no-volume-limit       remove the tenant's own volume limit; it then shares the node-wide one
  --staging-backups uint  backups and restores in progress at once
  --staging-size value    space for backups and restores in progress (default 0B)
  --volume-size value     space all volumes on the node may reserve (default 0B)
  --volumes uint          number of volumes on the node
```

## sfcli volume restore

```text
Usage: sfcli volume restore APP/VOLUME BACKUP --to APP/NEW-VOLUME [options]

Copies a ready backup into a new, unused volume on the backup's node.
The restored files are checked against the backup; databases inside still
need their own recovery. Subcommands list, show and cancel restores.

Commands:
  list    List the tenant's restores
  show    Show one restore
  cancel  Stop a restore that is still running

Options:
  --dry-run               only show what would change
  --generation number     generation number of the new volume (default 1)
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --max-size value        space to reserve while restoring, such as 10GiB (default 0B)
  --name name             restore name (default: r-DATE-TIME)
  --no-wait               return once the server accepts the change
  --size value            space to reserve for the new volume (at least --max-size) (default 0B)
  --to volume             new volume APP/VOLUME to restore into

Run 'sfcli volume restore COMMAND --help' for more about a command.
```

## sfcli volume restore list

```text
Usage: sfcli volume restore list [options]

List the tenant's restores
```

## sfcli volume restore show

```text
Usage: sfcli volume restore show RESTORE [options]

Show one restore
```

## sfcli volume restore cancel

```text
Usage: sfcli volume restore cancel RESTORE [options]

Stop a restore that is still running
```

## sfcli volume move

```text
Usage: sfcli volume move APP/VOLUME -f app.yaml | --plan FILE [options]

Stops the app, copies the volume to the node that app.yaml now names for
it, and deploys the app from app.yaml. The old copy stays on the source
node until 'sfcli volume delete APP/VOLUME --retained MOVE'.

Review first with --dry-run --save-plan FILE, then run exactly that plan
with --plan FILE.

The new deployment may need Secret Group approvals. Without them the
command asks for each group password on the terminal; scripts give
--group-password-fd REALM/GROUP=FD instead.

Commands:
  cancel  Stop a move that has not finished

Options:
  --dry-run                           only show what would change
  -f string                           app.yaml with the volume on its new node
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id id                             operation id to use instead of a new one
  --if-revision revision              change only if the record is still at this revision
  --max-entries uint                  most files and directories to copy (1..100000) (default 100000)
  --max-size value                    space to reserve for the copy, such as 10GiB (default 0B)
  --plan file                         run the plan saved in this file
  --save-plan file                    with --dry-run, save the plan to this file
  --transfer-timeout duration         longest time the copy may take (1s..24h) (default 15m0s)

Run 'sfcli volume move COMMAND --help' for more about a command.
```

## sfcli volume move cancel

```text
Usage: sfcli volume move cancel APP/VOLUME [options]

Stops the volume's current move before the new node takes over. Both
nodes remove what the move prepared and the volume stays on its source
node. A move whose plan expired before the copy started cannot continue;
cancel it and plan the move again.
```

## sfcli volume archive

```text
Usage: sfcli volume archive APP/VOLUME [options]

Packs the volume's files (tar, zstd unless --no-compress) into one package
sealed to the cluster key and the administrator's key, keeps it on a
storage root of the same node and empties the volume. The volume keeps
its name, owner and reserved size; nothing can use it until
'sfcli volume unarchive APP/VOLUME'.

The app must be down and its last writer must have stopped cleanly.
Subcommands list, show, cancel and discard archives; admin-key sets the
administrator's key every new package is also sealed to; open unseals a
package with that key when the cluster is lost.

Commands:
  list       List archives, of one volume or of the whole tenant
  show       Show one archive (default: the one that holds the volume)
  cancel     Stop an archive that is still packing
  discard    Delete an archived volume's package; the volume stays empty
  admin-key  Show or set the administrator's key new packages are sealed to (system administrator)
  rekey      Give an archive's data key to its owner node again with the administrator's key (system administrator)
  open       Unseal a package into a tar file with the administrator's key (no cluster needed)

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --max-entries uint      most files and directories to pack (1..100000) (default 100000)
  --max-size value        most bytes to pack, such as 10GiB (default: the volume's size) (default 0B)
  --name name             archive name (default: DATE-TIME)
  --no-compress           keep the package uncompressed (it is still sealed)
  --no-wait               return once the server accepts the change
  --store string          storage root on the volume's node to keep the package in (default: the node's archive default, else its default root)

Run 'sfcli volume archive COMMAND --help' for more about a command.
```

## sfcli volume archive list

```text
Usage: sfcli volume archive list [APP/VOLUME] [options]

List archives, of one volume or of the whole tenant
```

## sfcli volume archive show

```text
Usage: sfcli volume archive show APP/VOLUME [ARCHIVE] [options]

Show one archive (default: the one that holds the volume)
```

## sfcli volume archive cancel

```text
Usage: sfcli volume archive cancel APP/VOLUME [ARCHIVE] [options]

Stop an archive that is still packing
```

## sfcli volume archive discard

```text
Usage: sfcli volume archive discard APP/VOLUME [ARCHIVE] [options]

Delete an archived volume's package; the volume stays empty
```

## sfcli volume archive admin-key

```text
Usage: sfcli volume archive admin-key [options]

Every new package is sealed to two keys: the owner node's, which only
that node opens, and the administrator's, which
opens packages when the whole cluster is lost. Without --key-file this
prints both public keys.

--key-file takes a key file from 'sfcli cluster backup keygen'. Only its
public half is sent; keep the file outside the cluster. Packages made
before a change stay sealed to the key they were made with.

Options:
  --key-file file  key file whose public half becomes the administrator's key
```

## sfcli volume archive rekey

```text
Usage: sfcli volume archive rekey APP/VOLUME [ARCHIVE] [options]

An archive's data key is kept only by its owner node. When that node lost it
(its store, or a recovery that could not copy it), restoring waits. This
command asks the owner node for the package's header, opens the data key
here with --key-file (the key file given to 'volume archive admin-key'), seals
it to the owner node's own key and hands it back. The key file and the data key
never reach a node in the clear; nothing is written to the cluster's state.
It can be run again; the owner node checks the key against the package before
it keeps it.

Options:
  --accept-id-only  accept a 0.1.2.x package whose box is bound by the archive ID alone although another volume has an archive of that ID
  --key-file file   the administrator's key file
```

## sfcli volume archive open

```text
Usage: sfcli volume archive open PACKAGE-DIR [options]

PACKAGE-DIR is one archive's directory on the node's storage root,
<root>/.sfc-archive/<tenant>/<app>/<volume>/<archive>, holding data.mdbk and
manifest. Copy it off the node if the cluster is gone.

The package is unsealed with --key-file (the same key file given to
'volume archive admin-key'), decompressed and checked whole against its
manifest, and written to --out as a tar file (which must not exist). Unpack
it with 'tar -xpf FILE' (as root to keep the owners). A file that fails a
check is removed. The manifest's node key is printed so it can be
compared with the node that wrote it.

Options:
  --key-file file  the administrator's key file
  --out file       tar file to write (must not exist)
```

## sfcli volume unarchive

```text
Usage: sfcli volume unarchive APP/VOLUME [ARCHIVE] [options]

Unpacks the volume's package into the same, emptied volume on its node,
checks the files against the package and deletes the package. The app
can then be deployed again with 'sfcli app deploy'.

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
  --no-wait               return once the server accepts the change
```

## sfcli volume files

```text
Usage: sfcli volume files COMMAND [options]

Copies single files in and out of a volume without a container. Paths are
relative to the volume and directories end with '/'. A user needs a folder
grant ('sfcli volume files grant') unless they manage the tenant.

Commands:
  ls      List files under a directory of a volume
  get     Copy a file out of a volume
  put     Copy a local file into a volume
  rm      Delete a file in a volume
  grant   Let a user read and write under a directory
  revoke  Take a directory grant back from a user
  grants  List directory grants, of one volume or of the whole tenant

Run 'sfcli volume files COMMAND --help' for more about a command.
```

## sfcli volume files ls

```text
Usage: sfcli volume files ls NAME [DIRECTORY/] [options]

List files under a directory of a volume

Options:
  --after path  start after this path (from the previous page)
  --id ID       operation ID to use instead of a new one
```

## sfcli volume files get

```text
Usage: sfcli volume files get NAME PATH LOCAL-FILE [options]

Writes the file to LOCAL-FILE, which must not exist yet. The file appears only after all of it arrived and was checked.

Options:
  --id ID           operation ID to use instead of a new one; reuse it to finish an interrupted copy
  --max-size value  largest file to accept, such as 100MiB (default 0B)
```

## sfcli volume files put

```text
Usage: sfcli volume files put NAME LOCAL-FILE PATH [options]

Copy a local file into a volume

Options:
  --id ID           operation ID to use instead of a new one; reuse it to finish an interrupted copy
  --max-size value  largest size the file may have (default: its size now) (default 0B)
  --overwrite       replace the file if it exists
```

## sfcli volume files rm

```text
Usage: sfcli volume files rm NAME PATH [options]

Delete a file in a volume

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli volume files grant

```text
Usage: sfcli volume files grant NAME DIRECTORY/ USER [options]

Let a user read and write under a directory

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli volume files revoke

```text
Usage: sfcli volume files revoke NAME DIRECTORY/ USER [options]

Take a directory grant back from a user

Options:
  --dry-run               only show what would change
  --id id                 operation id to use instead of a new one
  --if-revision revision  change only if the record is still at this revision
```

## sfcli volume files grants

```text
Usage: sfcli volume files grants [NAME] [options]

List directory grants, of one volume or of the whole tenant
```
