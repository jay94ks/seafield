<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli build

## sfcli build

```text
Usage: sfcli build FOLDER -t REPOSITORY[:TAG] [options]

'sfcli build FOLDER -t shop/web:1.2' sends the folder to a builder node,
builds its Dockerfile there and pushes the image to the registry of the
tenant's build policy. The build output goes to standard error and the built
image's reference to standard output.

The files that <Dockerfile>.dockerignore, or else .dockerignore, excludes are
not sent, and the builder node asks only for content it does not hold from
this repository's last build. A send that stops part way is continued by
running the same command again. Stopping the command cancels the build,
unless its image is already being pushed. The build is not listed by
'sfcli build list'.

A folder with the name of a command below is given as ./NAME.

Commands:
  context  Build contexts and their versions
  draft    Edit a draft context's files and save them as a version
  run      Build an image from a context version (default the newest)
  list     List builds, newest first
  show     Show one build
  logs     Print a build's output
  cancel   Cancel a queued or running build
  delete   Delete a finished build's record
  cache    Build cache on the build nodes
  policy   Where and with how much the tenant's builds run

Options:
  --build-arg NAME=VALUE  set the build argument NAME=VALUE (repeat); it is not a place for secrets
  --dockerfile path       path of the Dockerfile inside the folder (default Dockerfile)
  --node node             builder node, when the build policy has several
  --platform OS/ARCH      build for OS/ARCH (repeat; default: every platform of the build policy)
  -t REPOSITORY[:TAG]     name the image REPOSITORY[:TAG] (repeat for more tags of the same repository; TAG default latest)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli build COMMAND --help' for more about a command.
```

## sfcli build context

```text
Usage: sfcli build context COMMAND [options]

Build contexts and their versions

Commands:
  list      List build contexts
  show      Show a build context (as build-context.yaml with -o yaml)
  create    Create a build context, or replace its settings
  delete    Delete a build context, or one of its versions
  check     Check that a Git context's repository can be read
  upload    Save a new version: a ZIP, or the Git context's current commit
  versions  List a context's kept versions
  ls        List the files of a version (default the newest)
  cat       Print one file of a version (default the newest)

Run 'sfcli build context COMMAND --help' for more about a command.
```

## sfcli build context list

```text
Usage: sfcli build context list [options]

List build contexts
```

## sfcli build context show

```text
Usage: sfcli build context show CONTEXT [options]

Show a build context (as build-context.yaml with -o yaml)
```

## sfcli build context create

```text
Usage: sfcli build context create CONTEXT -f build-context.yaml [options]

Creates the context from a file, or replaces the settings of an existing
one (after asking). The file (see docs/cli/build.md):

  version: 1
  kind: upload               # upload, git or draft
  node: node-a               # a node of the build policy
  dockerfile: Dockerfile     # default Dockerfile
  args: {NODE_ENV: production}
  secrets: [{id: npm, source: npm-token, key: token}]   # cluster/NAME: a cluster Secret
  repository: shop/web       # in the policy's registry
  tags: [latest]
  platforms: [linux/amd64]   # default: the policy's platforms
  git:                       # kind git only
    repository: https://git.example/shop/web.git
    ref: main
    path: web
    credential: git-read
    automatic: true

Options:
  -f string               build-context.yaml (required)
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the context is still at this revision
```

## sfcli build context delete

```text
Usage: sfcli build context delete CONTEXT [--version N] [options]

Deletes the context. Its versions must be deleted first, one at a time
with --version.

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the context is still at this revision
  --version number        delete this version number instead of the context
```

## sfcli build context check

```text
Usage: sfcli build context check CONTEXT [options]

Check that a Git context's repository can be read
```

## sfcli build context upload

```text
Usage: sfcli build context upload CONTEXT [FILE.zip] [options]

For a context of kind upload, sends FILE.zip (at most 500 MB) as a new
version. For kind git, saves the configured ref's current commit; no file is
given. A draft is saved with 'sfcli build draft freeze'.

If the upload stops part way, run the same command again with the same --id
(or 'sfcli op resume ID'): only what the builder node does not hold is sent.

Options:
  --id id  operation id; give the earlier one to continue (default: a new one)
```

## sfcli build context versions

```text
Usage: sfcli build context versions CONTEXT [options]

List a context's kept versions
```

## sfcli build context ls

```text
Usage: sfcli build context ls CONTEXT [--version N] [options]

List the files of a version (default the newest)

Options:
  --version number  version number (default: the newest)
```

## sfcli build context cat

```text
Usage: sfcli build context cat CONTEXT PATH [--version N] [options]

Writes the file to -O FILE, or to standard output.

Options:
  -O file           write to this new file instead of standard output
  --version number  version number (default: the newest)
```

## sfcli build draft

```text
Usage: sfcli build draft COMMAND [options]

Edit a draft context's files and save them as a version

Commands:
  ls      List the draft's files
  cat     Print one file of the draft
  put     Write a file into the draft
  rm      Delete a file or directory from the draft
  mv      Move a file or directory in the draft
  freeze  Save the draft's files as a new version

Run 'sfcli build draft COMMAND --help' for more about a command.
```

## sfcli build draft ls

```text
Usage: sfcli build draft ls CONTEXT [options]

List the draft's files
```

## sfcli build draft cat

```text
Usage: sfcli build draft cat CONTEXT PATH [options]

Print one file of the draft

Options:
  -O file  write to this new file instead of standard output
```

## sfcli build draft put

```text
Usage: sfcli build draft put CONTEXT PATH [LOCAL-FILE] [options]

Writes LOCAL-FILE (default: the file at PATH here) to PATH in the draft,
replacing what is there. A large file is sent in parts; if it stops part
way, run the same command with the same --id to continue.

Options:
  --executable            mark the file executable
  --id id                 edit id, to repeat or continue an edit (default: a new one)
  --if-revision revision  only if the draft is still at this revision
```

## sfcli build draft rm

```text
Usage: sfcli build draft rm CONTEXT PATH [options]

Delete a file or directory from the draft

Options:
  --id id                 edit id, to repeat an edit safely (default: a new one)
  --if-revision revision  only if the draft is still at this revision
```

## sfcli build draft mv

```text
Usage: sfcli build draft mv CONTEXT PATH NEW-PATH [options]

Move a file or directory in the draft

Options:
  --id id                 edit id, to repeat an edit safely (default: a new one)
  --if-revision revision  only if the draft is still at this revision
```

## sfcli build draft freeze

```text
Usage: sfcli build draft freeze CONTEXT [options]

Save the draft's files as a new version

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the draft is still at this revision
```

## sfcli build run

```text
Usage: sfcli build run CONTEXT [VERSION] [options]

Starts a build of one version of the context and waits until it ends.
The build's name is its operation ID. --logs prints the build output while
waiting. If the context mounts protected Vault secrets, their Group
passwords are asked for on the terminal, or read from --group-password-fd in
scripts.

Options:
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD (cluster: /GROUP) from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id id                             build name and operation id (default: a new one)
  --logs                              print the build output while waiting
  --no-wait                           return once the server accepts the change; check later with 'sfcli op show ID'
```

## sfcli build list

```text
Usage: sfcli build list [CONTEXT] [options]

List builds, newest first
```

## sfcli build show

```text
Usage: sfcli build show BUILD [options]

Show one build
```

## sfcli build logs

```text
Usage: sfcli build logs BUILD [options]

Print a build's output

Options:
  -f      keep printing until the build ends
  --tail  start from the last page
```

## sfcli build cancel

```text
Usage: sfcli build cancel BUILD [options]

Cancel a queued or running build

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the build is still at this revision
```

## sfcli build delete

```text
Usage: sfcli build delete BUILD [options]

Delete a finished build's record

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the build is still at this revision
```

## sfcli build cache

```text
Usage: sfcli build cache COMMAND [options]

Build cache on the build nodes

Commands:
  list   List build caches per node and context
  show   Show the entries of one build cache
  prune  Clear build caches

Run 'sfcli build cache COMMAND --help' for more about a command.
```

## sfcli build cache list

```text
Usage: sfcli build cache list [CONTEXT] [options]

List build caches per node and context

Options:
  --node string  only this node
```

## sfcli build cache show

```text
Usage: sfcli build cache show CACHE --node NODE [options]

Show the entries of one build cache

Options:
  --node string  node of the cache (required)
```

## sfcli build cache prune

```text
Usage: sfcli build cache prune [CONTEXT] [options]

Clears every build cache of the tenant, of one CONTEXT, of one --node or
one --cache. --unused-days keeps entries used more recently; --entry clears
only the named entries of one --cache.

Options:
  --cache string      only this cache (needs --node)
  --entry ID          only this entry ID of --cache (repeatable)
  --id id             operation id (default: a new one; several caches get -1, -2, ...)
  --no-wait           return once the server accepts the change; check later with 'sfcli op show ID'
  --node string       only caches on this node
  --unused-days uint  only entries unused for this many days
```

## sfcli build policy

```text
Usage: sfcli build policy COMMAND [options]

Where and with how much the tenant's builds run

Commands:
  show    Show the build policy as build-policy.yaml (-o json: the record)
  set     Set the build policy from a file
  delete  Delete the tenant's build policy (no new builds until one is set)

Run 'sfcli build policy COMMAND --help' for more about a command.
```

## sfcli build policy show

```text
Usage: sfcli build policy show [options]

Show the build policy as build-policy.yaml (-o json: the record)
```

## sfcli build policy set

```text
Usage: sfcli build policy set -f build-policy.yaml [options]

Sets the tenant's build policy. The file (see docs/cli/build.md):

  version: 1
  nodes: {node-a: data}       # node: storage root
  concurrency: 2
  timeout: 30m
  cpus: 2
  memory: 4GiB
  workspace: 10GiB
  cache: 20GiB
  registry: shop-registry
  platforms: [linux/amd64]
  builder: registry.example/moby/buildkit:v0.35
  cleanup: {threshold: 80%, unused: 14d}

Options:
  -f string               build-policy.yaml (required)
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the policy is still at this revision
```

## sfcli build policy delete

```text
Usage: sfcli build policy delete [options]

Delete the tenant's build policy. Its build contexts must be deleted and
no upload may be open. Records of finished builds and their images stay.

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the policy is still at this revision
```
