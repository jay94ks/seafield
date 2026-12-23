<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli login

## sfcli login

```text
Usage: sfcli login [USER] [options]

Logs in with a wallet key (the default), a password or a token. USER
defaults to --user, then the context's user. The key defaults to the
context's wallet key. A password or token is asked on the terminal, or read
from standard input with --stdin; it is never saved.

--approve-with KEY also signs the new password or token session with that
registered wallet key, which clusters that require independent approval ask
for.

Options:
  --approve-with key  wallet key that approves a password or token session
  --credential ID     credential ID when the user has more than one of that kind
  --key key           wallet key to log in with
  --password          log in with a password
  --stdin             read the password or token from standard input
  --token             log in with a token

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation
```
