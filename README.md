# knot-demux

Distributes the page update events of a [Knot](https://github.com/opendefensecloud/knot) instance to the receivers that its tenants register.

The project is in its first stage: users can log in through an OIDC identity provider, create tenants, invite others, register sinks and choose the Knot pages that each sink follows. Demux forwards the events of these pages. A page can be followed alone or with its subpages. Scripts can manage sinks through the API. The [specification](https://github.com/cypherfox/knot-demux/issues/2) describes where it is going, and [GLOSSARY.md](GLOSSARY.md) explains the terms.

## Development

You need Go, Node.js 24, Docker and make. `make help` lists all targets.

```sh
make -j test   # server, frontend and harness script tests
make build     # bin/knot-demux with the frontend inside
make generate  # after changing api/openapi.yaml, a migration or internal/db/queries.sql
```

For work on the frontend, start the server with `DEMUX_PUBLIC_URL=http://localhost:5173` and run `npm run dev` in `web/`. You need an OIDC client at an identity provider of your choice.

### Settings

| Variable | Meaning |
|---|---|
| `DEMUX_DATABASE_URL` | Required. Postgres URL. The role must own the database. Demux refuses superusers and roles with `BYPASSRLS`, because row-level security, which separates the tenants, does not apply to them. |
| `DEMUX_PUBLIC_URL` | Required. The address browsers use, such as `https://demux.example.com`. Use `https` except for development, as cookies are protected only then. |
| `DEMUX_KNOT_URL` | Required. The address of your Knot instance as demux reaches it, such as `https://knot.example.com`. |
| `DEMUX_HOOK_TOKEN` | Required. Knot must present this token to [send its events](#connecting-knot). At least 16 characters, for example from `openssl rand -hex 32`. |
| `DEMUX_OIDC_ISSUER` | Required. Issuer URL of the identity provider. |
| `DEMUX_OIDC_CLIENT_ID` | Required. |
| `DEMUX_OIDC_CLIENT_SECRET` | Leave empty for a public client. |
| `DEMUX_OIDC_SCOPES` | `openid profile email` by default. Add what your provider needs to send groups or roles. |
| `DEMUX_OIDC_REQUIRED_CLAIM`, `DEMUX_OIDC_REQUIRED_VALUE` | Let in only users whose claim contains the value, such as `groups` and `demux-users`. Without them, every user of the provider can log in. |
| `DEMUX_MAX_TENANTS_PER_USER` | How many existing tenants each user may have created, 10 by default. |
| `DEMUX_MAX_SINKS_PER_TENANT` | How many sinks a tenant may have, 50 by default. |
| `DEMUX_MAX_SUBSCRIPTIONS_PER_SINK` | How many pages a sink may follow, 500 by default. A page with its subpages counts as one. |
| `DEMUX_ENCRYPTION_KEY` | Required. Encrypts the tokens of sinks and the Knot keys of users in the database. 32 bytes in base64, for example from `openssl rand -base64 32`. All replicas need the same key. Keep a copy: without it, stored tokens and keys cannot be read any more. |
| `DEMUX_ALLOWED_RECEIVERS` | Exceptions from the [address rules](#addresses-of-sinks), separated by commas or spaces. |
| `DEMUX_ADDR` | Listen address, `:8080` by default. |

Register `<public URL>/auth/callback` as redirect URI and `<public URL>/` as post-logout redirect URI at the provider. The required claim can be a string, a list or an object whose keys are the values, as Zitadel sends roles. It is checked at login, and a login lasts 8 hours.

Invitations reach only users whose email address the provider has verified (`email_verified`). Demux sends no email.

`/healthz` answers while the process runs. `/readyz` answers 200 only while the database is reachable.

### Connecting Knot

Knot sends its events to demux through its change event hook. Set these variables on Knot:

| Variable | Value |
|---|---|
| `KNOT_CHANGE_EVENT_HOOK_URL` | `wss://demux.example.com/knot/events`, or `ws://` with the internal address on a trusted network |
| `KNOT_CHANGE_EVENT_HOOK_TOKEN` | the same value as `DEMUX_HOOK_TOKEN` |

Demux passes events on unchanged, in Knot's own protocol, once per URL and token. An event is forwarded only while the member who added the subscription can see the page in Knot. After a member loses access, events can go on for up to 5 minutes. If Knot's API is unreachable, the last known access counts for one hour.

Delivery is at most once: events are lost while a receiver is not connected. Every replica of demux connects to every receiver.

### Managing sinks by script

A member creates an API token on the page of the tenant, which also shows the address to use. Add a sink, let it follow a page with its subpages, and delete it:

```sh
sinks=https://demux.example.com/api/tenants/<tenant ID>/sinks
call() { curl -sS --fail-with-body -H "Authorization: Bearer $DEMUX_API_TOKEN" -H "Content-Type: application/json" "$@"; }

sink=$(call "$sinks" -d '{"name": "Search index", "type": "knot-websocket", "url": "wss://hooks.example.com/knot", "token": "s3cret"}' | jq -r .id)
call -X PATCH "$sinks/$sink/subscriptions" -d '{"set": [{"page_id": "<page ID in Knot>", "subtree": true}]}'
call -X DELETE "$sinks/$sink"
```

[api/openapi.yaml](api/openapi.yaml) describes all operations. Those that list `apiToken` accept one.

An API token acts for the member who created it, in this tenant only, and can manage nothing but sinks and their subscriptions. Subscriptions added with it depend on that member's Knot key. It has no expiry date. It stops working when the member or an admin revokes it, when the member leaves the tenant, and when demux refuses the member's login because the required claim is missing.

### Addresses of sinks

A sink's URL must use `wss://` and its host must resolve to public addresses only. Otherwise users could make demux connect to systems in your network. Demux checks this when a sink is saved and again on every connection. `DEMUX_ALLOWED_RECEIVERS` allows exceptions, for which plain `ws://` works too:

| Entry | Allows |
|---|---|
| `receiver.example.internal` | this host |
| `*.hooks.svc.cluster.local` | every host below this domain |
| `10.1.0.0/16`, `10.1.2.3` | hosts that resolve to these addresses |

Names are looked up without DNS search domains, so a Kubernetes service needs its full name, such as `receiver.hooks.svc.cluster.local`, unless its host is listed.

Users get the same answer for a private host as for one that does not exist.

## End-to-end tests

The harness installs Postgres, Zitadel, Knot and demux into a new namespace, runs the browser tests in a pod there, and removes the namespace, whether or not the tests pass. It also needs kubectl, Helm, curl, jq and, for a local cluster, kind.

```sh
make e2e-local                       # creates and reuses a local kind cluster
make e2e E2E_CONTEXT=my-cluster      # uses a context from your kubeconfig
```

| Variable | Meaning |
|---|---|
| `E2E_CONTEXT` | Required by `make e2e`. The harness never falls back to the current context. |
| `E2E_REGISTRY` | Registry prefix to push the images to, such as `ghcr.io/me`. Required unless the context is a local kind cluster. The cluster must be able to pull from it. |
| `E2E_KEEP` | Set to `1` to keep the namespace for debugging. |

Each run writes logs to `.e2e/logs/<namespace>/`. After a failure they include the logs of every pod.

## Installation

The Helm chart is in [deploy/helm/knot-demux](deploy/helm/knot-demux). There are no published images yet.
