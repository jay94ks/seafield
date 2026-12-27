# FAQ

## Which headers does ingress add to requests?

A request that reaches your app through an ingress route carries:

| Header | Value |
|---|---|
| `X-Forwarded-For` | IP address of the client that connected to the ingress |
| `X-Forwarded-Proto` | `https` or `http` |
| `X-Forwarded-Host` | Host name the client asked for |

`Host` is passed on unchanged. Ingress removes any `X-Forwarded-For`,
`X-Forwarded-Proto`, `X-Forwarded-Host` and `Forwarded` header the client sent
and writes its own, so you can trust these values on requests that came through
ingress. `X-Real-IP` is not added, and one sent by a client is passed through
unchanged: do not rely on it.

## I have a proxy or CDN in front. How do I get the visitor's address?

`X-Forwarded-For` then holds the address of the proxy, because the proxy is
what connected to the ingress. Read the header your proxy sets for the visitor's
address, and trust it only if nothing but the proxy can reach your ingress.

## What source address does my app see on the connection from ingress?

Not the visitor's: read that from `X-Forwarded-For`. The socket address is one
of these:

| Where the ingress server is | Source address |
|---|---|
| The server the container runs on | The gateway address of the app's network on that server |
| A server that is not part of the app's network | The same gateway address: the container's server opens the connection for it |
| Another server that is part of the app's network | That server's node address, in `10.254.240.0/20` |

So an app that trusts proxies by address should trust the gateway address of
its network on each server it can run on, and `10.254.240.0/20`. The address
changes when the container moves to another server.

## Which ports must be open between servers?

UDP 7443, or the port in `listen` in [node.yaml](reference/node-yaml.md).
Ingress servers also need their listening ports, usually TCP 80 and 443, and
UDP 443 for HTTP/3.

## Do I need Docker Engine on the servers?

No. The `sfcd` package brings its own container engine and does not depend on
Docker Engine or the system's `containerd`.

## How many servers should vote?

A change needs more than half of the voting servers. With two voters both must
be up. With three, one may be down. See [start a cluster](start/cluster.md).

## Does removing a server move its apps?

No. Stop or move them first. A volume on that server stays there.

# Problems in earlier versions

`sfcli cluster status` shows the version of every server.

## Fixed in 0.1.2.50

Upgrade if you run an older version and see one of these.

| What you see | What was wrong |
|---|---|
| A deployment stays in `verifying` while it waits for a job (`depends_on: service_completed_successfully`). | A service with a health check on the same server could keep other apps' reports from arriving. |
| An app answers 503 and its deployment stays in `verifying`; ingress runs on a different server than the containers. | Servers without ingress did not tell the ingress server about their containers. |
| After an app is taken down and deployed again, one service answers 503 although its container runs. | The ingress server could drop the container's report. |
| `sfcli ingress list` or `ingress show` says `NODE_UNREACHABLE` although traffic works. | A display error on servers that only run ingress. |
| Memory use of `sfcd` grows by hundreds of megabytes while an app is deployed. | Old copies of the app were kept in memory. |

## Fixed after 0.1.2.50

These are fixed in this source (0.1.2.84). The newest published packages are 0.1.2.50, so build from source or wait
for the next release.

| What you see | What to do on 0.1.2.50 |
|---|---|
| Deploying a change to ingress routes is refused with `TRANSITION_REQUIRED`. | Run `sfcli app down APP`, then deploy again. The app is unavailable in between; check how your volumes are declared first. In later versions, routes to a service the ingress already serves change in place; a route to a new service is still refused. |
| A request that matches only a middle part of your path rules gets 404 instead of going to the wildcard rule above. | Add an explicit route for that path. |
| A new or replaced container cannot be reached from a server that is only in another, bridged network. | Change or redeploy something on that network, or upgrade when the release is out. |
| A container stays stopped after the engine stops or the server reboots. | Start it with `sfcli app restart APP SERVICE`. |
| A deploy stays unfinished and a corrected file does not get through. | Keep the app running and look at `sfcli app show APP --operation`. Do not run `app down` just to clear it. |
| The name of a deleted registry or volume cannot be used again. | Use another name. |
