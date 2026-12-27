<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli user

## sfcli user

```text
Usage: sfcli user COMMAND [options]

Manage user accounts and their keys, passwords and sessions

Commands:
  list            List user accounts (system administrator)
  show            Show an account and its credentials (system administrator)
  create          Create a user account (system administrator)
  disable         Turn an account off: every session ends, nothing is removed (system administrator)
  enable          Turn an account on again (system administrator)
  delete          Delete a turned-off account (system administrator)
  key             Add or disable a user's login keys (system administrator)
  compat          Set, list or delete your passwords and tokens for external tools (docker login)
  issue-password  Set a user's password (read from the terminal or standard input)
  issue-token     Issue a single-use login token into a file
  password        Set or change your own password (read from the terminal or standard input)
  revoke-session  End one session of an account
  scope           Change the actions an account may sign and its key-only login (system administrator)

Global options:
  --context context   use this context instead of the current one
  -o format           output format: table, json or yaml (default table)
  --reason string     reason recorded with the change (up to 512 characters)
  --tenant tenant     work in this tenant instead of the context's
  --timeout duration  give up waiting for the server after this long (default 30s)
  --user user         act as this saved user
  -y                  do not ask for confirmation

Run 'sfcli user COMMAND --help' for more about a command.
```

## sfcli user list

```text
Usage: sfcli user list [options]

List user accounts (system administrator)
```

## sfcli user show

```text
Usage: sfcli user show USER [options]

Show an account and its credentials (system administrator)
```

## sfcli user create

```text
Usage: sfcli user create USER [options]

Create a user account. Without --public-key the account has no way to
log in yet; add one with 'user key add', 'user issue-password' or
'user issue-token'. A system administrator needs a key from the start.

Options:
  --admin           make the user a system administrator
  --automation      an account for scripts: keys only, no passwords or tokens
  --id ID           operation ID (default: a new one)
  --key-name name   name of that key on the account (default key)
  --public-key key  the user's Ed25519 public key in hex
```

## sfcli user disable

```text
Usage: sfcli user disable USER [options]

Turn an account off: every session ends, nothing is removed (system administrator)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
```

## sfcli user enable

```text
Usage: sfcli user enable USER [options]

Turn an account on again (system administrator)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
```

## sfcli user delete

```text
Usage: sfcli user delete USER [options]

Delete an account that is turned off ('user disable' first). In the
same change its memberships, keys, passwords, tokens, compat passwords and
recovery card are removed. The name may be used again at once; the
account's ID is never given to another account, so what it made (a
standalone container, a build) stays and never belongs to a new account.
This cannot be undone.

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  delete only if the account is still at this revision
```

## sfcli user key

```text
Usage: sfcli user key COMMAND [options]

Add or disable a user's login keys (system administrator)

Commands:
  add      Add a login key to an account
  disable  Disable a login key; its sessions end (every session of the account before per-credential revisions)

Run 'sfcli user key COMMAND --help' for more about a command.
```

## sfcli user key add

```text
Usage: sfcli user key add USER KEY --public-key HEX [options]

Add a login key named KEY to an account. Every session of the account
ends: the user logs in again. --operations limits what the key may do to
the listed server actions; the user's roles still apply.

When this is the account's first key or password, a recovery card comes
with it: it is written to --card-out (default recovery-card-SERIAL.png and
.md here) before the key is added. Hand it to the user.

Options:
  --card-out file         write a first recovery card to this file (.png or .md)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --operations actions    only these server actions, separated by commas
  --public-key key        Ed25519 public key in hex
```

## sfcli user key disable

```text
Usage: sfcli user key disable USER KEY [options]

Disable a login key; its sessions end (every session of the account before per-credential revisions)

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
```

## sfcli user compat

```text
Usage: sfcli user compat COMMAND [options]

Set, list or delete your passwords and tokens for external tools (docker login)

Commands:
  create    Set your compat password, or add a compat token, for external tools
  list      List compat passwords and tokens: purposes, scope, expiry (never the secret)
  delete    Delete a compat password or token (yours, or any as a system administrator)
  refresh   Exchange a pair compat token's refresh for an access token
  keys      Add or remove a federation rule's registered public keys
  exchange  Exchange an outside JWT (a CI's OIDC token) for an access token

Run 'sfcli user compat COMMAND --help' for more about a command.
```

## sfcli user compat create

```text
Usage: sfcli user compat create --kind password|token|federation --purpose registry[,s3,sftp]|* [--scope-tenant NAME...|--cluster] [options]

Set the password external tools use with your user name, for one or more
purposes: registry (docker login), s3, sftp, or * for every one. It is read
from the terminal or standard input (6 characters or more, not starting
with sfr_, not your account password), or made for you with --generate and
shown once. It opens only the listed tenants (default: every tenant you
belong to) or, for a system administrator, the cluster (--cluster), and
always only what your roles allow now. Your cluster sessions stay.

With --kind token it adds a compat token named --name instead: this
computer makes a random sfr_ token and shows it once; the cluster keeps
only its SHA-256. An account holds up to 20 tokens, each deleted on its
own, and they may share purposes. Use it as the password with your user
name (docker login -u NAME --password-stdin). It stops working after
--expires (default 30d; 0 for never). A system administrator may add one
to another account with --account (an automation account, for example),
naming --scope-tenant or --cluster.

With --format pair the token is a refresh written to --refresh-file (never
shown): exchange it with "sfcli user compat refresh" for an access token
that lasts the cluster's access token lifetime, and use that as the
password. Every exchange replaces the refresh in the file; a refresh used
again after it was replaced turns the token off.

With --kind federation it adds a trust rule named --name for an outside
issuer's JWTs (a CI's OIDC tokens) instead: --issuer (the JWT's iss),
--audience (a value its aud must hold), --claim NAME=VALUE rules (a sub
rule is required; VALUE* matches a prefix), and the issuer's public keys
from --key-file (a JWK, with --kid if it has none, or a JWKS document).
Keys are registered here beforehand; the cluster never fetches them.
Exchange a JWT with "sfcli user compat exchange"; --max-lifetime caps the
access token it gives.

Options:
  --account user         token: add it to another user (system administrator)
  --audience value       federation: a value the JWT's aud must hold
  --claim NAME=VALUE     federation: NAME=VALUE the JWT must carry (VALUE* = prefix; repeat; sub required)
  --cluster              it opens the cluster instead of tenants (system administrator)
  --expires long         it stops working after this long (90d, 12h); default never for a password, 30d for a token, 0 for never
  --format bearer        token: bearer (used as the password) or pair (a refresh exchanged for access tokens) (default bearer)
  --generate             make a password and show it once
  --issuer issuer        federation: the JWT issuer (iss)
  --key-file file        federation: JWK or JWKS file with the issuer's public keys
  --kid kid              federation: the kid of a single JWK that has none
  --kind kind            compat credential kind: password or token (default password)
  --max-lifetime string  federation: cap on the access token it gives (10m, 1h)
  --name name            token: its name (an ID, unique in the account)
  --node node            voter node that stores it (default: the one you are connected to)
  --purpose purposes     purposes, separated by commas, or * for all
  --read-only            read only (registry: pull only)
  --refresh-file file    pair token: new file that receives the refresh
  --scope-tenant tenant  a tenant it opens (repeat; default: every tenant you belong to)
```

## sfcli user compat list

```text
Usage: sfcli user compat list [options]

List compat passwords and tokens: purposes, scope, expiry (never the secret)

Options:
  --account user  another user's (system administrator)
```

## sfcli user compat delete

```text
Usage: sfcli user compat delete ID [--account NAME] [--scope-tenant NAME] [options]

Delete a compat password or token (yours, or any as a system administrator)

Options:
  --account user          another user's (system administrator)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --scope-tenant tenant   remove only this tenant from its scope (it is deleted when none is left)
```

## sfcli user compat refresh

```text
Usage: sfcli user compat refresh --registry HOST[:PORT] --refresh-file FILE [options]

Exchange the refresh in --refresh-file (from user compat create --kind
token --format pair) at a registry's token endpoint for an access token,
printed on standard output: use it as the password with your user name
(docker login -u NAME --password-stdin). It lasts the cluster's access
token lifetime (cluster access-policy).

Every exchange replaces the refresh: this computer makes the next one, keeps
it in FILE.next until the exchange succeeds, then moves it over FILE. If an
exchange gets no answer, run the command again: it sends the same next
refresh. A refresh used again after it was replaced turns the token off
(COMPAT_REFRESH_REUSED); add a new one then.

Options:
  --ca-file file        PEM file with the registry's CA certificate (default: the system's)
  --refresh-file file   file holding the refresh
  --registry authority  registry authority (HOST[:PORT]) whose token endpoint takes it
```

## sfcli user compat keys

```text
Usage: sfcli user compat keys NAME [--add-file FILE [--kid KID]] [--remove KID...] [--account USER] [options]

Add keys from a JWK or JWKS file and remove keys by kid, in one change at the
rule's current revision. One key always stays. When the issuer rotates its
signing key, add the new key before it is used and remove the old one
after: the cluster never fetches keys, and a token signed by an
unregistered key is refused.

Options:
  --account string  another account's rule (system administrator)
  --add-file file   JWK or JWKS file with keys to add
  --kid kid         the kid of a single JWK that has none
  --remove kid      kid of a key to remove (repeat)
```

## sfcli user compat exchange

```text
Usage: sfcli user compat exchange --registry HOST[:PORT] --account NAME --token-file FILE|- [options]

Send an outside issuer's JWT to a registry's token endpoint (OAuth2 token
exchange) for the account named by --account, and print the access token on standard
output: use it as the password with that user name. Exactly one of the
account's federation rules must take the JWT. The access token lasts the
rule's cap, the cluster's access token lifetime or the JWT's own end,
whichever comes first. Each JWT is exchanged once per node.

Options:
  --account account     the account the rule belongs to
  --ca-file file        PEM file with the registry's CA certificate (default: the system's)
  --registry authority  registry authority (HOST[:PORT])
  --token-file file     file holding the JWT, or - for standard input
```

## sfcli user issue-password

```text
Usage: sfcli user issue-password USER [--profile PROFILE] [options]

Set a user's password (read from the terminal or standard input)

Options:
  --card-out file         write a first recovery card to this file (.png or .md); it comes with the account's first password or key
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --name name             name of the credential on the account (default password)
  --node node             node that stores it; for builtin a voter (default: the one you are connected to)
  --profile profile       credential provider profile: builtin (the cluster's own store) or the external Vault installed on the node (default: that Vault if installed, else builtin)
  --replace               replace the account's enabled password in the same change (a reset; needs the account-self-password feature)
```

## sfcli user issue-token

```text
Usage: sfcli user issue-token USER [--profile PROFILE] --out FILE [options]

Issue a single-use login token into a file

Options:
  --expires 1h            how long the token logs in: 1h, 24h or 7d (default 24h)
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --name name             name of the credential on the account (default token)
  --node node             node that stores it; for builtin a voter (default: the one you are connected to)
  --out file              write the token to this new file (mode 0600)
  --profile profile       credential provider profile: builtin (the cluster's own store) or the external Vault installed on the node (default: that Vault if installed, else builtin)
```

## sfcli user password

```text
Usage: sfcli user password [options]

Sets the password of the account you are signed in as, and turns its old
password off in the same change. With a password already set it asks for the
current one (or reads --current-file); without one you must be signed in
with your private key, which proves the change. The new password needs at
least 6 characters. An administrator resets another account's password with
'sfcli user issue-password USER --replace'.

Options:
  --current-file file  read the current password from this file (its first line)
  --id ID              operation ID (default: a new one)
```

## sfcli user revoke-session

```text
Usage: sfcli user revoke-session USER SESSION [options]

End one session of an account

Options:
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
```

## sfcli user scope

```text
Usage: sfcli user scope USER [options]

--add and --remove change the account's action limit, one action or more
(comma separated); adding to an account with no limit starts one.
--unlimited lifts the limit. --key-only on|off allows private-key logins
only, or again passwords and tokens. Adding an action the limit has, or
removing one it lacks, is refused (someone changed it since). Every session
of the account ends.

Options:
  --add names             comma-separated action names to allow, such as restart-task,pause-app-cd
  --id ID                 operation ID (default: a new one)
  --if-revision revision  change only if the account is still at this revision
  --key-only on           on or off: private-key logins only
  --remove names          comma-separated action names to take out of the limit
  --unlimited             lift the action limit
```
