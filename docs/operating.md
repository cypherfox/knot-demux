# Operating knot-demux

Demux receives the page events of one Knot instance and passes them on to the receivers that its tenants register. This guide covers installing it on Kubernetes, connecting Knot, all settings, and keeping an eye on it. [GLOSSARY.md](../GLOSSARY.md) explains the terms.

## What you need

- A Kubernetes cluster and Helm
- A Postgres database. The harness tests demux with Postgres 18.
- An OIDC identity provider
- A Knot instance with the change event hook, and permission to change its settings
- An ingress controller, and certificates for demux, the identity provider and Knot. If a private CA signed them, see [Private CA](#private-ca).

## Installing

**1. Choose a version** from the [releases](https://github.com/cypherfox/knot-demux/releases). The image and the Helm chart of a release have the same version, such as `0.1.0` for the tag `v0.1.0`. The image runs on amd64 and arm64. With the GitHub CLI, you can check that it was built by this repository's release workflow:

```sh
gh attestation verify oci://ghcr.io/cypherfox/knot-demux:0.1.0 --repo cypherfox/knot-demux
```

To run a version that isn't released, build the image with `docker build`, push it to a registry of yours, set `image.repository` and `image.tag`, and use `deploy/helm/knot-demux` from your checkout as the chart.

**2. Create the database.** The role must own it and must be an ordinary role: demux refuses to start as a superuser or with `BYPASSRLS`, because Postgres would then not separate the tenants.

```sql
CREATE ROLE demux LOGIN PASSWORD 'choose-one';
CREATE DATABASE demux OWNER demux;
```

**3. Register demux at your identity provider** as a web application that uses the authorization code flow:

- Redirect URI: `https://demux.example.com/auth/callback`
- Post-logout redirect URI: `https://demux.example.com/`

Invitations reach only users whose email address the provider has verified (`email_verified`).

**4. Store the secrets:**

```sh
kubectl create namespace demux
kubectl -n demux create secret generic demux-secrets \
  --from-literal=url='postgres://demux:choose-one@postgres.example.com:5432/demux' \
  --from-literal=client-secret='<from the identity provider>' \
  --from-literal=hook-token="$(openssl rand -hex 32)" \
  --from-literal=encryption-key="$(openssl rand -base64 32)"
```

Keep a copy of the encryption key apart from the database backups. Without it, nobody can read the stored sink tokens and Knot keys any more. You can [change the key](#changing-the-encryption-key) later.

**5. Write `values.yaml`:**

```yaml
replicaCount: 2
publicUrl: https://demux.example.com
database:
  existingSecretName: demux-secrets
encryption:
  existingSecretName: demux-secrets
knot:
  url: https://knot.example.com
  existingSecretName: demux-secrets
oidc:
  issuer: https://idp.example.com
  clientId: demux
  existingSecretName: demux-secrets
  # Without these two, every user of the identity provider can log in.
  requiredClaim: groups
  requiredValue: demux-users
  # Many providers send groups or roles only if asked. Zitadel, for example,
  # needs its claim urn:zitadel:iam:org:project:roles as a scope as well.
  # scopes: openid profile email groups
ingress:
  enabled: true
  # Needed if your cluster has no default ingress class.
  # className: traefik
  host: demux.example.com
  tls:
    - hosts: [demux.example.com]
      secretName: demux-tls
```

**6. Install:**

```sh
helm install demux oci://ghcr.io/cypherfox/charts/knot-demux --version 0.1.0 \
  --namespace demux --values values.yaml --wait
```

The pods become ready without contacting the identity provider or Knot, so check both: open the public URL and log in, then [connect Knot](#connecting-knot). If the login fails, look for "login failed" in the log output, which gives the reason.

Demux creates its tables when it starts. Any user who can log in can create a tenant; there is no administrator across tenants.

## Connecting Knot

Knot sends its events to demux through its change event hook. Set these variables on Knot:

| Variable | Value |
|---|---|
| `KNOT_CHANGE_EVENT_HOOK_URL` | `wss://demux.example.com/knot/events`, or `ws://` with the internal address on a trusted network |
| `KNOT_CHANGE_EVENT_HOOK_TOKEN` | the same value as `DEMUX_HOOK_TOKEN`, which is `hook-token` in the Secret above |

In Knot's Helm chart, these are `changeEventHook.url`, and `changeEventHook.tokenSecretName` with `changeEventHook.tokenSecretKey`. Knot accepts `wss://` only with a publicly trusted certificate.

If Knot runs in the same cluster, the internal address is `ws://demux-knot-demux.demux.svc.cluster.local/knot/events` for the release and namespace used above. `kubectl -n demux get service` shows the name of the service. This copies the token to Knot's namespace, here `knot`:

```sh
kubectl -n knot create secret generic demux-hook --from-literal=hook-token="$(
  kubectl -n demux get secret demux-secrets -o jsonpath='{.data.hook-token}' | base64 -d)"
```

Knot's `values.yaml` then needs:

```yaml
changeEventHook:
  url: ws://demux-knot-demux.demux.svc.cluster.local/knot/events
  tokenSecretName: demux-hook
  tokenSecretKey: hook-token
```

Demux passes events on unchanged, in Knot's own protocol, once per URL and token. An event is forwarded only while the member who added the subscription can see the page in Knot. After a member loses access, events can go on for up to 5 minutes. If Knot's API is unreachable, the last known access counts for one hour.

Delivery is at most once: events are lost while a receiver is not connected. Every replica of demux connects to every receiver.

Knot keeps these connections open, so a proxy in front of demux must support WebSockets and must not close them while they are quiet for 30 seconds, the time between two pings.

To check the connection, look for "Knot connected" in demux's log output, or at the metric `demux_knot_connections`. Each pod of Knot opens one connection.

Users then add a Knot API key of their own, with the `read` scope only. Demux reads pages with it, and never sees pages that its owner can't see.

## Settings

The chart sets these environment variables. Those without a chart value are fixed there.

| Variable | Chart value | Meaning |
|---|---|---|
| `DEMUX_DATABASE_URL` | `database` | Required. Postgres URL. The role must own the database. Demux refuses superusers and roles with `BYPASSRLS`, because row-level security, which separates the tenants, does not apply to them. |
| `DEMUX_PUBLIC_URL` | `publicUrl` | Required. The address browsers use, such as `https://demux.example.com`. Use `https` except for development, as cookies are protected only then. |
| `DEMUX_KNOT_URL` | `knot.url` | Required. The address of your Knot instance as demux reaches it, such as `https://knot.example.com`. |
| `DEMUX_HOOK_TOKEN` | `knot.hookToken` | Required. Knot must present this token to [send its events](#connecting-knot). At least 16 characters, for example from `openssl rand -hex 32`. |
| `DEMUX_OIDC_ISSUER` | `oidc.issuer` | Required. Issuer URL of the identity provider. |
| `DEMUX_OIDC_CLIENT_ID` | `oidc.clientId` | Required. |
| `DEMUX_OIDC_CLIENT_SECRET` | `oidc.clientSecret` | Leave empty for a public client. |
| `DEMUX_OIDC_SCOPES` | `oidc.scopes` | `openid profile email` by default. Add what your provider needs to send groups or roles. |
| `DEMUX_OIDC_REQUIRED_CLAIM`, `DEMUX_OIDC_REQUIRED_VALUE` | `oidc.requiredClaim`, `oidc.requiredValue` | Let in only users whose claim contains the value, such as `groups` and `demux-users`. Without them, every user of the provider can log in. |
| `DEMUX_MAX_TENANTS_PER_USER` | `limits.tenantsPerUser` | How many existing tenants each user may have created, 10 by default. |
| `DEMUX_MAX_SINKS_PER_TENANT` | `limits.sinksPerTenant` | How many sinks a tenant may have, 50 by default. |
| `DEMUX_MAX_SUBSCRIPTIONS_PER_SINK` | `limits.subscriptionsPerSink` | How many pages a sink may follow, 500 by default. A page with its subpages counts as one. |
| `DEMUX_ENCRYPTION_KEY` | `encryption.key` | Required. Encrypts the tokens of sinks and the Knot keys of users in the database. 32 bytes in base64, for example from `openssl rand -base64 32`. All replicas need the same key. Keep a copy: without it, stored tokens and keys cannot be read any more. |
| `DEMUX_PREVIOUS_ENCRYPTION_KEY` | `encryption.previousKey` | Only while [changing the key](#changing-the-encryption-key): the old one. |
| `DEMUX_ALLOWED_RECEIVERS` | `allowedReceivers` | Exceptions from the [address rules](#addresses-of-sinks), separated by commas or spaces. |
| `SSL_CERT_DIR` | `trustedCA` | Directory with certificates of a [private CA](#private-ca). |
| `DEMUX_ADDR` | – | Listen address, `:8080` by default. |
| `DEMUX_METRICS_ADDR` | – | Listen address of the [metrics](#metrics), `:9090` by default. |

Each secret can also come from an existing Kubernetes Secret, as above. The comments in [values.yaml](../deploy/helm/knot-demux/values.yaml) describe these and the other values of the chart.

The required claim can be a string, a list, or an object whose keys are the values, as Zitadel sends roles. It must be at the top level of the token. Demux checks it at login, and a login lasts 8 hours. Someone who loses the claim can therefore go on for up to 8 hours in the browser. Their API tokens work until they try to log in again, an admin revokes them, or they are removed from the tenant.

## Private CA

Demux trusts the public certificate authorities. If a private one signed the certificate of your identity provider, of Knot or of a receiver, store its certificate next to demux:

```sh
kubectl -n demux create configmap private-ca --from-file=ca.crt
```

Then name it in `values.yaml`:

```yaml
trustedCA:
  configMapName: private-ca
```

`ca.crt` must be in PEM format and can contain several certificates. Use `secretName` instead for a Secret, and `key` if the file has another name. The public authorities stay trusted. Demux reads the file only once, so restart it after a change: `kubectl -n demux rollout restart deployment demux-knot-demux`.

If the log output says "certificate signed by unknown authority", the CA is missing or is the wrong one.

This setting covers only demux's own connections. Knot still accepts `wss://` only with a publicly trusted certificate, so [connect it](#connecting-knot) by the internal address.

## Changing the encryption key

Change the key if someone else may have seen it. Demux then encrypts the stored sink tokens and Knot keys again. Users don't notice, and events are still forwarded.

This needs demux 0.2.0 or later. If the key is in the Secret `demux-secrets` as above:

**1. Store the new key, and the old one as the previous key:**

```bash
old=$(kubectl -n demux get secret demux-secrets -o jsonpath='{.data.encryption-key}' | base64 -d)
new=$(openssl rand -base64 32)
kubectl -n demux patch secret demux-secrets --type merge --patch-file /dev/stdin <<EOF
{"stringData": {"encryption-key": "$new", "previous-encryption-key": "$old"}}
EOF
```

Keep a copy of the new key. You still need the old one for database backups from before the change.

**2. Restart demux and wait for the old pods to end:**

```bash
kubectl -n demux rollout restart deployment demux-knot-demux
kubectl -n demux rollout status deployment demux-knot-demux
```

**3. Wait for the message** `all stored secrets use the new encryption key` in the log of each pod. It appears within about a minute after the last old pod has ended:

```bash
kubectl -n demux logs -l app.kubernetes.io/name=knot-demux --prefix --tail=-1 | grep 'encryption key'
```

If demux reports stored secrets that fit neither key, they were unreadable before too. Their users must enter them again.

**4. Remove the old key** and restart demux again:

```bash
kubectl -n demux patch secret demux-secrets --type json -p '[{"op": "remove", "path": "/data/previous-encryption-key"}]'
kubectl -n demux rollout restart deployment demux-knot-demux
```

If the key is in your `values.yaml` instead, set `encryption.key` and `encryption.previousKey`, run `helm upgrade`, and remove `previousKey` after the message in step 3.

A sink token or Knot key that a user enters during the restart can't be read by the old pods, so they may show it as a problem until they end.

If someone could read the database as well as the old key, changing the key isn't enough: replace the sink tokens and Knot keys too.

## Addresses of sinks

A sink's URL must use `wss://` and its host must resolve to public addresses only. Otherwise users could make demux connect to systems in your network. Demux checks this when a sink is saved and again on every connection. `DEMUX_ALLOWED_RECEIVERS` allows exceptions, for which plain `ws://` works too:

| Entry | Allows |
|---|---|
| `receiver.example.internal` | this host |
| `*.hooks.svc.cluster.local` | every host below this domain |
| `10.1.0.0/16`, `10.1.2.3` | hosts that resolve to these addresses |

Names are looked up without DNS search domains, so a Kubernetes service needs its full name, such as `receiver.hooks.svc.cluster.local`, unless its host is listed.

Users get the same answer for a private host as for one that does not exist.

## Metrics

Each pod serves Prometheus metrics at `/metrics` on port 9090, which the chart names `metrics`. The Service and the Ingress leave this port out, because it asks for no password. Let Prometheus find the pods, for example with a PodMonitor of the Prometheus Operator:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  name: demux
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: knot-demux
  podMetricsEndpoints:
    - port: metrics
```

| Metric | Meaning |
|---|---|
| `demux_knot_connections` | Open connections of Knot to this pod |
| `demux_targets{state}` | Targets that this pod is `connected` to or `disconnected` from |
| `demux_events_received_total{kind}` | Events from Knot, by kind of change |
| `demux_events_forwarded_total` | Events sent to targets. One received event can go to none or to many. |
| `demux_events_dropped_total{reason}` | Events that a target should have received: it was `not_connected`, its queue of 4096 events was full (`queue_full`), or the connection ended first (`connection_lost`) |

The metrics contain no tenants, URLs or pages. The usual metrics of Go programs are there too.

Every pod connects to every target, but Knot sends each event to only one pod. So add up the connections and events of all pods. Useful alerts:

| Expression | Means |
|---|---|
| `sum(demux_knot_connections) == 0` | Knot is not connected, and all events are lost. Check the hook's address and token in Knot. |
| `sum(increase(demux_events_dropped_total{reason!="not_connected"}[15m])) > 0` | A receiver is too slow or its connection breaks off. |

A rising `not_connected` or `demux_targets{state="disconnected"}` usually means that a tenant's own receiver is down. The tenant sees the error next to the sink.

## Running it

- **Health:** `/healthz` answers while the process runs. `/readyz` answers 200 only while the database is reachable.
- **Logs** are JSON on standard error. They contain no sink URLs, page titles, tenant names or secrets. Who changed what in a tenant is in its audit log, which only the tenant's admins can read and which goes back 90 days. Deleting a tenant deletes its audit log too.
- **Backups:** Postgres holds all data. Back it up, and keep the encryption key elsewhere.
- **Upgrades:** run `helm upgrade` with the new `--version`. Demux changes its tables when it starts, and there is no way back to an older version except restoring a backup.
- **Restarts:** events that arrive while no pod is running are lost, as Knot doesn't repeat them. With two or more replicas, Knot reconnects to another pod. On Kubernetes 1.30 or later, a pod that is being stopped keeps serving for 5 more seconds, so that with two or more replicas the web pages stay available. On older versions, some requests can fail during a restart or an upgrade.
