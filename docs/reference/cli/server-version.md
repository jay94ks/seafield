<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli server-version

## sfcli server-version

```text
sfcli [--cluster CONTEXT | --config FILE] [--tenant TENANT] [--user USER] COMMAND [options]
sfcli [account options] login --user USER --method private-key (--key NAME | --key-file PRIVATE.pem)
sfcli [account options] login --user USER --method password [--credential ID] [--password-stdin] [--approval-key NAME]
sfcli [account options] login --user USER --method token [--credential ID] [--token-stdin] [--approval-key NAME]
--approval-key explicitly selects a registered user key in the wallet to approve the exact password/token session without widening its scopes. Private-key login uses its own registered key.
sfcli [account options] enroll-admin --user-id ID --user USER (--key NAME | --key-file PRIVATE.pem) --request-id ID
sfcli [account options] server-version (responding daemon metadata; no login/wallet/quorum)
sfcli [account options] whoami | logout [--resume-original]
Successful login credentials coexist in the encrypted wallet. With multiple saved accounts --user is required; no recent-login/default-profile fallback. --username is a login/enrollment alias and must agree with --user.
Requires auth: user. Password/token use protected TTY or explicit stdin and a configured system credential backend. Wallet passwords use protected TTY or SFC_WALLET_PASSWORD_FILE (a mode 0600 file); SFC_NONINTERACTIVE=1 forbids prompts. Repeated logout queries the original pending request; --resume-original explicitly submits that unchanged intent.
```
