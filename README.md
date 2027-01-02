# knot-demux

Distributes the page update events of a [Knot](https://github.com/opendefensecloud/knot) instance to the receivers that its tenants register.

Users log in through an OIDC identity provider, create tenants, invite others, register sinks and choose the Knot pages that each sink follows, alone or with their subpages. Demux forwards the events of these pages. Admins of a tenant see which members can't access followed pages, and who changed what. Scripts can manage sinks through the API.

- [Operator guide](docs/operating.md): installing demux, connecting Knot, all settings, and metrics
- [Specification](https://github.com/cypherfox/knot-demux/issues/2)
- [Glossary](GLOSSARY.md)

## Development

You need Go, Node.js 24, Docker and make. `make help` lists all targets.

```sh
make -j test   # server, frontend and harness script tests
make build     # bin/knot-demux with the frontend inside
make generate  # after changing api/openapi.yaml, a migration or internal/db/queries.sql
```

For work on the frontend, start the server with `DEMUX_PUBLIC_URL=http://localhost:5173` and run `npm run dev` in `web/`. You need an OIDC client at an identity provider of your choice. The [operator guide](docs/operating.md#settings) lists all settings.

## Managing sinks by script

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

## Releasing

Push a tag on `main` with the version, such as `v0.1.0`, or `v0.2.0-rc.1` for a pre-release:

```sh
git tag v0.1.0 origin/main && git push origin v0.1.0
```

The [release workflow](.github/workflows/release.yml) runs all tests again. Then it publishes the image `ghcr.io/cypherfox/knot-demux` and the Helm chart `oci://ghcr.io/cypherfox/charts/knot-demux` under this version, and creates a GitHub release that lists the changes. Don't move a tag that is released: choose a new version instead.
