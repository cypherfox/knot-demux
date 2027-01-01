#!/usr/bin/env bash
# Checks that run.sh never touches a cluster that was not named explicitly.
# Fake tools record every call, so this test needs no cluster.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failures=0

for tool in kubectl helm docker kind; do
  cat >"$tmp/$tool" <<'FAKE'
#!/usr/bin/env bash
echo "$(basename "$0") $*" >>"$CALLS"
if [[ "$*" == "config get-contexts -o name" ]]; then echo "kind-other"; fi
FAKE
  chmod +x "$tmp/$tool"
done

# check <name> <expected message> [VAR=value...]
check() {
  local name=$1 want=$2 out status
  shift 2
  : >"$tmp/calls"
  out=$(env -u E2E_CONTEXT CALLS="$tmp/calls" PATH="$tmp:$PATH" "$@" bash "$here/run.sh" 2>&1)
  status=$?
  if [[ $status -ne 2 ]]; then
    echo "FAIL $name: exit status $status, want 2"
    failures=$((failures + 1))
  elif [[ $out != *"$want"* ]]; then
    echo "FAIL $name: output does not contain '$want': $out"
    failures=$((failures + 1))
  elif grep -qvE '^kubectl config get-contexts' "$tmp/calls"; then
    echo "FAIL $name: a tool was called:"
    cat "$tmp/calls"
    failures=$((failures + 1))
  else
    echo "ok   $name"
  fi
}

check "no context named" "E2E_CONTEXT"
check "empty context" "E2E_CONTEXT" E2E_CONTEXT=
check "unknown context" "kind-missing" E2E_CONTEXT=kind-missing

exit $((failures > 0))
