<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli image

## sfcli image

```text
Usage: sfcli image COMMAND [options]

Images in registries: list, show, push, usages, delete

Commands:
  list          List the repositories of a registry, or the images of one repository
  show          Resolve an image and show its digest, platforms and trust
  resolve       Print the image pinned by digest (for scripts)
  pull-content  Download an image's manifest, config or one layer
  push          Send an image of this computer's Docker into a built-in registry
  usages        Show which apps, tasks and builds use an image or an external source
  delete        Delete one image from a registry

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli image COMMAND --help' for more about a command.
```

## sfcli image list

```text
Usage: sfcli image list REGISTRY [REPOSITORY] [options]

List the repositories of a registry, or the images of one repository

Options:
  --external  REGISTRY is an external source
```

## sfcli image show

```text
Usage: sfcli image show IMAGE [options]

Resolve an image and show its digest, platforms and trust
```

## sfcli image resolve

```text
Usage: sfcli image resolve IMAGE [options]

Print the image pinned by digest (for scripts)
```

## sfcli image pull-content

```text
Usage: sfcli image pull-content IMAGE@DIGEST --kind manifest|config|layer [options]

Downloads one part of an image pinned by digest to -O FILE, or to standard
output when it is a pipe. --digest names the config or layer (from the
manifest). A partial file is removed if the download fails. Long downloads
may need a larger --timeout.

Options:
  -O file          write to this new file instead of standard output
  --digest string  digest of the config or layer
  --kind string    manifest, config or layer (default manifest)
```

## sfcli image push

```text
Usage: sfcli image push IMAGE[:TAG] --registry NAME [options]

Reads IMAGE from the container engine on this computer (DOCKER_HOST picks
another one) and sends it into the registry through sfcd, so this computer
needs no DNS name or certificate of the registry. The repository is IMAGE's
path without a registry host unless --repository says otherwise, and the tag
is IMAGE's (latest when it has none). A temporary copy of the image is kept
in the user's cache folder while the command runs. Layers the registry
already has are not sent again, so running the same command after an
interruption continues it. A tag that already points at another image is
shown, with the apps that use it, and moves only after you confirm.
--dry-run shows the plan only.

Options:
  --dry-run                show what would change and send nothing
  --registry NAME          built-in registry NAME (required)
  --repository repository  repository in the registry
```

## sfcli image usages

```text
Usage: sfcli image usages IMAGE | --source NAME [options]

Show which apps, tasks and builds use an image or an external source

Options:
  --source string  external source instead of an image
```

## sfcli image delete

```text
Usage: sfcli image delete REGISTRY REPOSITORY:TAG|REPOSITORY@DIGEST [options]

Deletes one tag or digest. An image an app still uses is not deleted.
Run 'sfcli registry gc REGISTRY' afterwards to free its space.

Options:
  --dry-run   only show what would be deleted
  --external  REGISTRY is an external source
  --id id     operation id (default: a new one)
  --no-wait   return once the server accepts the change; check later with 'sfcli op show ID'
```
