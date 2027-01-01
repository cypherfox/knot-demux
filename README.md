# knot-demux

Distributes the page update events of a [Knot](https://github.com/opendefensecloud/knot) instance to the receivers that its tenants register.

The project is in its first stage: the server starts, migrates its database and serves a start page. The [specification](https://github.com/cypherfox/knot-demux/issues/2) describes where it is going, and [GLOSSARY.md](GLOSSARY.md) explains the terms.

## Development

You need Go, Node.js 24, Docker and make. `make help` lists all targets.

```sh
make -j test   # server, frontend and harness script tests
make build     # bin/knot-demux with the frontend inside
```

For work on the frontend, start the server and run `npm run dev` in `web/`.

### Settings

| Variable | Meaning |
|---|---|
| `DEMUX_DATABASE_URL` | Required. Postgres URL. The role must own the database and must not be a superuser. |
| `DEMUX_ADDR` | Listen address, `:8080` by default. |

`/healthz` answers while the process runs. `/readyz` answers 200 only while the database is reachable.

## End-to-end tests

The harness installs Postgres, Zitadel, Knot and demux into a new namespace, runs the browser tests in a pod there, and removes the namespace, whether or not the tests pass. It also needs kubectl, Helm and, for a local cluster, kind.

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
