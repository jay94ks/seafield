<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli enroll

## sfcli enroll

```text
Usage: sfcli enroll USER [options]

Only a newly initialized cluster accepts this, once, signed with the
bootstrap admin key given to 'sfcd init'. Running it again with the same
user finishes the same request.

Options:
  --key key     wallet key registered as the bootstrap admin key
  --user-id ID  stable user ID (default: USER)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation
```
