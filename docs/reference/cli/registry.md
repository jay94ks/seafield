<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli registry

## sfcli registry

```text
Usage: sfcli registry COMMAND [options]

Built-in image registries and external image sources

Commands:
  list      List the tenant's registries
  show      Show one registry
  create    Create a registry on a fixed Volume
  start     Start a stopped registry and wait until it serves
  stop      Stop a registry and wait until it has stopped (images are kept)
  delete    Delete a stopped registry (its Volume and data are kept)
  gc        Free the space of image layers no image uses any more
  prune     Delete old images that match conditions
  login     Print a short-lived registry password for docker login
  export    Save the registry's tagged images to an OCI layout tar
  import    Push the images of an OCI layout tar into the registry
  external  External image sources apps may pull from

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli registry COMMAND --help' for more about a command.
```

## sfcli registry list

```text
Usage: sfcli registry list [options]

List the tenant's registries
```

## sfcli registry show

```text
Usage: sfcli registry show NAME [options]

Show one registry
```

## sfcli registry create

```text
Usage: sfcli registry create NAME [options]

Creates a built-in registry that stores its images on a fixed Volume of the
tenant and serves them at --authority (host[:port]). TLS uses the cluster
certificate store's certificate for the authority host, so that host must be
inside a registered domain (sfcli domain) with a linked certificate. It runs on
the Volume's node and starts right away.

The Volume must already exist as a tenant volume (not an app's): register it
on its node with 'sfcli volume register' before this command.

Options:
  --address string    listen address IP:port (default 0.0.0.0 and the authority's port)
  --authority string  address clients use, host[:port] (required)
  --id id             operation id (default: a new one)
  --max-size value    space for images, such as 50GiB (default: the Volume's size) (default 0B)
  --node string       node to run on (default: the Volume's node)
  --volume string     fixed Volume that stores the images (required)
```

## sfcli registry start

```text
Usage: sfcli registry start NAME [options]

Start a stopped registry and wait until it serves

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the registry is still at this revision
  --no-wait               return once the server accepts the change; check later with 'sfcli op show ID'
```

## sfcli registry stop

```text
Usage: sfcli registry stop NAME [options]

Stop a registry and wait until it has stopped (images are kept)

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the registry is still at this revision
  --no-wait               return once the server accepts the change; check later with 'sfcli op show ID'
```

## sfcli registry delete

```text
Usage: sfcli registry delete NAME [options]

Delete a stopped registry (its Volume and data are kept)

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the registry is still at this revision
```

## sfcli registry gc

```text
Usage: sfcli registry gc NAME [options]

Free the space of image layers no image uses any more

Options:
  --id id    operation id (default: a new one)
  --no-wait  return once the server accepts the change; check later with 'sfcli op show ID'
```

## sfcli registry prune

```text
Usage: sfcli registry prune NAME [options]

Lists the images that match the conditions, asks, then deletes them.
Images that apps use are kept. --external prunes an external source instead
of a built-in registry.

Options:
  --dry-run                only list what would be deleted
  --exclude-tag tag        never delete this tag (repeatable)
  --external               NAME is an external source
  --gc                     free the space afterwards (built-in registries only)
  --id id                  operation id (default: a new one)
  --keep uint              keep this many newest images per repository
  --no-wait                return once the server accepts the change; check later with 'sfcli op show ID'
  --older-than duration    only images uploaded at least this long ago, such as 720h
  --protect digest         never delete this digest (repeatable)
  --repository repository  only this repository (repeatable; default all)
  --untagged               also delete images without a tag
```

## sfcli registry login

```text
Usage: sfcli registry login NAME [options]

Prints a short-lived password for one repository of a built-in registry on
standard output, for example:

  sfcli registry login shop-registry --repository shop/web --push | \
    docker login registry.shop.test --username admin --password-stdin

The password is never printed to a terminal. The user name is the one you
are logged in as (the "user" row of 'sfcli whoami'); in a script, take it
from 'sfcli whoami -o json | jq -r .username'.

For a plain docker login with a password of your own, which keeps working,
set a compat password: 'sfcli user compat create --kind password --purpose
registry'.

Options:
  --catalog            list repositories instead (no pull or push)
  --push               allow push as well as pull
  --repository string  repository the password is for (required unless --catalog)
```

## sfcli registry export

```text
Usage: sfcli registry export NAME --out FILE [options]

Writes every tagged image of the registry (or of --repository, and only
--tag) to FILE as one OCI image layout in a tar, which skopeo and crane also
read. The tags are pinned to their digests when the export starts, so later
pushes do not change the file; an image deleted meanwhile fails the export.
The file is written next to FILE and renamed when it is complete. Images go
between this computer and the registry's address directly.

Options:
  --out file               new tar file to write (required)
  --repository repository  only this repository (repeat)
  --tag tag                only this tag (repeat)
```

## sfcli registry import

```text
Usage: sfcli registry import NAME --file FILE [options]

Pushes every tagged image of the OCI layout tar FILE (from 'sfcli registry
export', skopeo or crane) into the registry under its own repository and tag.
Images keep their digests. Blobs the registry already has are not sent again, so running the
same import again after an interruption continues it. A tag that already
points at another digest is shown, with the apps that use it, and moves only
after you confirm. --repository names the repository of images the file
does not say (a file from another tool). --dry-run shows the plan only.

Options:
  --dry-run                show what would change and send nothing
  --file file              tar file to read (required)
  --repository repository  repository for images the file has none for
```

## sfcli registry external

```text
Usage: sfcli registry external COMMAND [options]

External image sources apps may pull from

Commands:
  list    List external sources
  show    Show one external source
  add     Add or update an external source
  bind    Start the source's reader on a node
  unbind  Stop the source's reader
  remove  Remove an external source
  check   Log in to the source and optionally read one image
  pulls   Show recent pulls through external sources

Run 'sfcli registry external COMMAND --help' for more about a command.
```

## sfcli registry external list

```text
Usage: sfcli registry external list [options]

List external sources
```

## sfcli registry external show

```text
Usage: sfcli registry external show NAME [options]

Show one external source
```

## sfcli registry external add

```text
Usage: sfcli registry external add NAME [options]

Adds an external image source, or updates one with the same name. The
authority and repository of a name cannot change. Credentials are Vault
values (sfcli secret): --secret names the secret, --username-key and
--password-key its keys.

Options:
  --auth string           none, password or token (default none)
  --authority string      registry host[:port], such as docker.io (required)
  --ca [REALM/]ID         Vault secret [REALM/]ID with a private CA certificate
  --ca-key string         key of the certificate in --ca (default ca.crt)
  --disabled              add it switched off
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the source is still at this revision
  --password-key string   key of the password or token in --secret (default password)
  --repository string     repositories allowed: a path, prefix/** or ** (default **)
  --secret [REALM/]ID     Vault secret [REALM/]ID with the credential
  --username-key string   key of the user name in --secret (default username)
```

## sfcli registry external bind

```text
Usage: sfcli registry external bind NAME --node NODE [options]

Starts the reader that pulls through this source on --node. A source has
one reader; unbind it before moving it to another node. If the source uses
protected Vault secrets, their Group passwords are asked for on the terminal,
or read from --group-password-fd in scripts.

Options:
  --group-password-fd REALM/GROUP=FD  for scripts: read the password of REALM/GROUP=FD (cluster: /GROUP) from that open file descriptor (repeat) (default explicit protected Group descriptors)
  --id id                             operation id (default: a new one)
  --if-revision revision              only if the source is still at this revision
  --node string                       node that runs the reader (required)
```

## sfcli registry external unbind

```text
Usage: sfcli registry external unbind NAME [options]

Stop the source's reader

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the source is still at this revision
```

## sfcli registry external remove

```text
Usage: sfcli registry external remove NAME [options]

Remove an external source

Options:
  --id id                 operation id (default: a new one)
  --if-revision revision  only if the source is still at this revision
```

## sfcli registry external check

```text
Usage: sfcli registry external check NAME [options]

Log in to the source and optionally read one image

Options:
  --image string  also read this image's manifest and layers
```

## sfcli registry external pulls

```text
Usage: sfcli registry external pulls [options]

Show recent pulls through external sources
```
