<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->

# sfcli service-call

## sfcli service-call

```text
sfcli [account options] service-call APP SERVICE --port N --path /path [--scheme http|https] [--insecure-skip-verify] [--header NAME=VALUE ...] [--body-file FILE] [--timeout-ms N] [--tenant TENANT]
One POST to a currently healthy owned Task. Requires call-service scope/current manager rights. Body ≤256KiB, response ≤64KiB, timeout ≤30s; redirects/proxies and arbitrary hosts are disabled. HTTPS verifies the Task IP against system/installed tenant CAs unless explicitly skipped.
No automatic retry or journal: timeout/unknown/relay failure may follow an applied remote effect. Inspect the service before any explicit retry.
```
