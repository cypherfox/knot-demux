#!/usr/bin/env bash
# Installs Postgres, Zitadel, Knot and demux into a new namespace of a named
# cluster, runs the browser tests there, and removes the namespace again.
#
#   E2E_CONTEXT   required: kubeconfig context to use. There is no default, so
#                 that a run never lands in the wrong cluster.
#   E2E_REGISTRY  registry prefix to push images to, e.g. ghcr.io/me. Required
#                 unless the context belongs to a local kind cluster.
#   E2E_KEEP      set to 1 to keep the namespace for debugging.
set -euo pipefail

ZITADEL_CHART_VERSION=10.5.0
KNOT_CHART_VERSION=0.15.0

usage_error() {
  echo "error: $*" >&2
  exit 2
}

[[ -n ${E2E_CONTEXT:-} ]] || usage_error "set E2E_CONTEXT to the kubeconfig context to use"
grep -qxF -- "$E2E_CONTEXT" <<<"$(kubectl config get-contexts -o name)" ||
  usage_error "kubeconfig has no context named '$E2E_CONTEXT'"

kind_cluster=
if [[ -z ${E2E_REGISTRY:-} ]]; then
  if [[ $E2E_CONTEXT == kind-* ]] && grep -qxF -- "${E2E_CONTEXT#kind-}" <<<"$(kind get clusters 2>/dev/null)"; then
    kind_cluster=${E2E_CONTEXT#kind-}
  else
    usage_error "'$E2E_CONTEXT' is not a local kind cluster: set E2E_REGISTRY to a registry it can pull from"
  fi
fi

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
ns=demux-e2e-$(date +%s)-$RANDOM
logs=$root/.e2e/logs/$ns
mkdir -p "$logs"
created=

k() { kubectl --context "$E2E_CONTEXT" --namespace "$ns" "$@"; }
h() { helm --kube-context "$E2E_CONTEXT" --namespace "$ns" "$@"; }
say() { printf '[%3ds] %s\n' "$SECONDS" "$*"; }

collect_logs() {
  say "collecting logs in $logs"
  k get all,events -o wide >"$logs/overview.txt" 2>&1 || true
  k describe pods >"$logs/pods.txt" 2>&1 || true
  local pod previous
  for pod in $(k get pods -o name 2>/dev/null); do
    k logs "$pod" --all-containers --prefix >"$logs/${pod#pod/}.log" 2>&1 || true
    # Only containers that restarted have a previous log.
    previous=$(k logs "$pod" --all-containers --prefix --previous 2>/dev/null || true)
    if [[ -n $previous ]]; then
      printf '%s\n' "$previous" >"$logs/${pod#pod/}.previous.log"
    fi
  done
}

finish() {
  local status=$?
  trap - EXIT
  trap '' INT TERM
  local running
  running=$(jobs -p)
  # shellcheck disable=SC2086 # one argument per process
  [[ -z $running ]] || kill $running 2>/dev/null || true
  wait || true
  if [[ -n $created ]]; then
    [[ $status -eq 0 ]] || collect_logs
    if [[ ${E2E_KEEP:-} == 1 ]]; then
      say "kept namespace $ns; remove it with: kubectl --context $E2E_CONTEXT delete namespace $ns"
    else
      say "removing namespace $ns"
      # Nothing in there is worth a graceful shutdown. Once the namespace is
      # terminating, no controller can replace the deleted pods.
      kubectl --context "$E2E_CONTEXT" delete namespace "$ns" --wait=false >/dev/null || true
      k delete pods --all --grace-period=1 --wait=false >/dev/null 2>&1 || true
      kubectl --context "$E2E_CONTEXT" wait --for=delete "namespace/$ns" --timeout=180s >/dev/null || {
        echo "error: namespace $ns was not removed" >&2
        [[ $status -ne 0 ]] || status=1
      }
    fi
  fi
  if [[ $status -eq 0 ]]; then say "passed"; else say "FAILED (status $status)"; fi
  exit "$status"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# step <name> <command...> runs a command with its output in a log file, which
# is shown only if the command fails. The subshell keeps `set -e` working,
# which bash switches off inside a tested command.
step() {
  local name=$1 status=0
  shift
  say "$name: started"
  set +e
  (
    set -e
    "$@"
  ) >"$logs/step-$name.log" 2>&1
  status=$?
  set -e
  if [[ $status -ne 0 ]]; then
    say "$name: FAILED"
    sed "s/^/  $name | /" "$logs/step-$name.log" >&2
    return 1
  fi
  say "$name: done"
}

# publish <name> <build context> builds an image, makes it available to the
# cluster and writes its reference to a file. The tag is derived from the
# content, so unchanged images are not loaded again.
publish() {
  local name=$1 context=$2 id ref
  # Look the ID up by a tag of this run: the ID that --iidfile reports is not
  # usable with every Docker image store.
  docker build --provenance=false --tag "$name:$ns" "$context"
  id=$(docker image inspect --format '{{.Id}}' "$name:$ns")
  ref=${E2E_REGISTRY:-localhost}/$name:${id:7:12}
  docker tag "$name:$ns" "$ref"
  docker image rm "$name:$ns" # removes only the tag
  if [[ -n $kind_cluster ]]; then
    kind load docker-image "$ref" --name "$kind_cluster"
  else
    docker push "$ref"
  fi
  echo "$ref" >"$logs/$name.ref"
}

# Creates a private CA, which demux is told to trust, and a certificate for the
# receiver in e2e/tests/forwarding.spec.ts.
create_certificates() {
  local dir
  dir=$(mktemp -d)
  # shellcheck disable=SC2064 # the directory is known now
  trap "rm -rf '$dir'" EXIT
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj '/CN=e2e CA' \
    -keyout "$dir/ca.key" -out "$dir/ca.crt"
  openssl req -newkey rsa:2048 -nodes -subj '/CN=receiver' \
    -keyout "$dir/tls.key" -out "$dir/tls.csr"
  openssl x509 -req -days 2 -in "$dir/tls.csr" -CA "$dir/ca.crt" -CAkey "$dir/ca.key" -CAcreateserial \
    -extfile <(echo 'subjectAltName=DNS:receiver') -out "$dir/tls.crt"
  k create configmap private-ca --from-file="$dir/ca.crt"
  k create secret tls receiver-tls --cert="$dir/tls.crt" --key="$dir/tls.key"
}

install_postgres() {
  k apply -f e2e/manifests/postgres.yaml
  k rollout status deployment/postgres --timeout=180s
}

install_zitadel() {
  # The timeout is shorter than the 5-minute deadline of the chart's jobs, at
  # which Kubernetes deletes their pods and with them the logs.
  h install zitadel zitadel --repo https://charts.zitadel.com --version "$ZITADEL_CHART_VERSION" \
    --values e2e/values/zitadel.yaml --wait --timeout 4m
}

# Registers demux in Zitadel and creates four users, of whom only bob lacks
# the role that demux requires. The client's ID and secret go to a values file.
provision_zitadel() {
  local token forward port policy project user id
  token=$(k get secret iam-admin-pat -o jsonpath='{.data.pat}' | base64 -d)
  # Not through k: $! would be the shell around kubectl, and killing that would
  # leave kubectl running.
  kubectl --context "$E2E_CONTEXT" --namespace "$ns" port-forward service/zitadel :8080 >"$logs/port-forward.log" &
  forward=$!
  # shellcheck disable=SC2064 # the process is known now
  trap "kill $forward" EXIT
  for _ in {1..100}; do
    port=$(sed -n 's/^Forwarding from 127.0.0.1:\([0-9]*\) .*/\1/p' "$logs/port-forward.log")
    [[ -z $port ]] || break
    sleep 0.1
  done
  [[ -n $port ]] || { echo "error: cannot reach Zitadel" >&2; return 1; }

  # zitadel <method> <path> [body]. Zitadel finds its instance by host name.
  # It reports ready before its REST gateway has reached its own gRPC server.
  # Until then the gateway answers 503 without having done anything.
  zitadel() {
    local response='' status=''
    for _ in {1..60}; do
      response=$(curl --silent --show-error --max-time 20 --write-out '\n%{http_code}' --request "$1" \
        --header 'Host: zitadel:8080' --header "Authorization: Bearer $token" \
        --header 'Content-Type: application/json' ${3:+--data "$3"} "http://127.0.0.1:$port$2") || true
      status=${response##*$'\n'}
      response=${response%$'\n'*}
      [[ $status == 503 ]] || break
      sleep 1
    done
    if [[ $status != 2* ]]; then
      echo "error: Zitadel answered $1 $2 with $status: $response" >&2
      return 1
    fi
    printf '%s\n' "$response"
  }

  # Without this, every first login is interrupted by an offer to set up MFA.
  policy=$(zitadel GET /admin/v1/policies/login |
    jq -e '.policy | del(.details, .isDefault) | .mfaInitSkipLifetime = "0s"')
  zitadel PUT /admin/v1/policies/login "$policy"

  project=$(zitadel POST /management/v1/projects '{"name": "demux", "projectRoleAssertion": true}' | jq -er .id)
  zitadel POST "/management/v1/projects/$project/roles" '{"roleKey": "demux-user", "displayName": "demux user"}'
  # devMode allows plain http.
  zitadel POST "/management/v1/projects/$project/apps/oidc" '{
    "name": "demux",
    "appType": "OIDC_APP_TYPE_WEB",
    "authMethodType": "OIDC_AUTH_METHOD_TYPE_BASIC",
    "grantTypes": ["OIDC_GRANT_TYPE_AUTHORIZATION_CODE"],
    "responseTypes": ["OIDC_RESPONSE_TYPE_CODE"],
    "redirectUris": ["http://demux/auth/callback"],
    "postLogoutRedirectUris": ["http://demux/"],
    "devMode": true
  }' | jq -e '{oidc: {clientId: (.clientId // error), clientSecret: (.clientSecret // error)}}' >"$logs/demux-client.json"

  for user in alice bob carol dave; do
    id=$(zitadel POST /v2/users/human "$(jq -n --arg name "$user" '{
      username: $name,
      profile: {givenName: ($name[:1] | ascii_upcase + $name[1:]), familyName: "Example"},
      email: {email: ($name + "@example.com"), isVerified: true},
      password: {password: "Password1!", changeRequired: false}
    }')" | jq -er .userId)
    [[ $user == bob ]] || zitadel POST "/management/v1/users/$id/grants" \
      "{\"projectId\": \"$project\", \"roleKeys\": [\"demux-user\"]}"
  done
}

install_knot() {
  k apply -f e2e/manifests/forwarding.yaml
  h install knot oci://ghcr.io/opendefensecloud/charts/knot --version "$KNOT_CHART_VERSION" \
    --values e2e/values/knot.yaml --wait --timeout 5m
}

install_demux() {
  local ref
  ref=$(<"$logs/knot-demux.ref")
  h install demux deploy/helm/knot-demux --values e2e/values/demux.yaml --values "$logs/demux-client.json" \
    --set "image.repository=${ref%:*}" --set-string "image.tag=${ref##*:}" \
    --wait --timeout 3m
}

run_tests() {
  local ref verdict=
  ref=$(<"$logs/knot-demux-e2e.ref")
  k apply -f - >/dev/null <<YAML
apiVersion: batch/v1
kind: Job
metadata:
  name: browser-tests
spec:
  backoffLimit: 0
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: playwright
          image: $ref
          volumeMounts: [{ name: tls, mountPath: /tls }]
      volumes: [{ name: tls, secret: { secretName: receiver-tls } }]
YAML
  # The output can be followed once the container has started or finished.
  for _ in {1..120}; do
    [[ $(k get pods -l job-name=browser-tests -o jsonpath='{.items[*].status.phase}') =~ ^(Running|Succeeded|Failed)$ ]] && break
    sleep 1
  done
  k logs --follow job/browser-tests | tee "$logs/browser-tests.log" || true
  # Read the verdict from the job itself, as following can break off.
  for _ in {1..60}; do
    verdict=$(k get job browser-tests -o jsonpath='{.status.succeeded}/{.status.failed}')
    case $verdict in
      1/*) return 0 ;;
      */1) return 1 ;;
    esac
    sleep 1
  done
  echo "error: the browser tests did not finish (job status '$verdict')" >&2
  return 1
}

# Restarts demux while another pod keeps sending requests, none of which may fail.
restart_demux() {
  local ref state=
  ref=$(<"$logs/knot-demux-e2e.ref")
  k run restart-requests --image="$ref" --restart=Never --command -- node restart.mjs
  k wait --for=condition=Ready pod/restart-requests --timeout=60s
  for _ in {1..30}; do
    [[ -z $(k logs restart-requests) ]] || break
    sleep 1
  done
  k rollout restart deployment/demux
  k rollout status deployment/demux --timeout=120s
  # The old pods are still shutting down when the rollout counts as complete.
  sleep 10
  k exec restart-requests -- node -e 'process.kill(1, "SIGTERM")'
  for _ in {1..30}; do
    state=$(k get pod restart-requests -o jsonpath='{.status.phase}')
    [[ $state == Running ]] || break
    sleep 1
  done
  k logs restart-requests
  [[ $state == Succeeded ]]
}

# wait_all <pid...> fails if any of the background steps failed.
wait_all() {
  local pid failed=0
  for pid in "$@"; do wait "$pid" || failed=1; done
  return "$failed"
}

say "namespace $ns in context $E2E_CONTEXT"
kubectl --context "$E2E_CONTEXT" create namespace "$ns" >/dev/null
created=1

step certificates create_certificates
step image-demux publish knot-demux . &
demux_image=$!
step image-tests publish knot-demux-e2e e2e &
tests_image=$!
step postgres install_postgres

# Demux needs the client that is registered in Zitadel.
{
  step zitadel install_zitadel
  step zitadel-setup provision_zitadel
} &
zitadel=$!
step knot install_knot &
knot=$!
wait_all "$demux_image" "$zitadel"
step demux install_demux &
wait_all "$tests_image" "$knot" $!

say "running the browser tests"
run_tests
step restart restart_demux
