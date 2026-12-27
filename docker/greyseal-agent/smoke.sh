#!/usr/bin/env bash
# Smoke test for the greyseal-agent image. No model calls: the container
# runs with --network none. Checks that every pinned tool runs, the image
# runs as the host user, and OpenCode resolves the baked permission
# {edit: ask, bash: ask, webfetch: deny} for every agent even when the global
# config and the working directory's opencode.json both try to allow everything.
#
# Usage: docker/greyseal-agent/smoke.sh [image]   (default greyseal-agent:<AGENT_IMAGE_VERSION>)
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$here/versions.env"
image="${1:-greyseal-agent:${AGENT_IMAGE_VERSION}}"
rt="${CONTAINER_RUNTIME:-docker}"

fail() { echo "FAIL: $*" >&2; exit 1; }

run() {
  "$rt" run --rm --network none --read-only --tmpfs /tmp:rw,size=64m \
    --cap-drop ALL \
    -e XDG_DATA_HOME=/tmp/data -e XDG_STATE_HOME=/tmp/state \
    -e XDG_CACHE_HOME=/tmp/cache -e XDG_CONFIG_HOME=/tmp/config \
    -e OPENCODE_DISABLE_MODELS_FETCH=1 \
    "$image" bash -c "$1"
}

echo "== tools"
run 'go version && node --version && git --version && rg --version | head -n1 && jq --version && gh --version | head -n1 && opencode --version'

echo "== versions"
out="$(run 'go version; node --version; gh --version | head -n1; opencode --version')"
grep -q "go${GO_VERSION} " <<<"$out" || fail "go is not ${GO_VERSION}"
grep -q "v${NODE_VERSION}" <<<"$out" || fail "node is not ${NODE_VERSION}"
grep -q "gh version ${GH_VERSION} " <<<"$out" || fail "gh is not ${GH_VERSION}"
grep -q "${OPENCODE_VERSION}" <<<"$out" || fail "opencode is not ${OPENCODE_VERSION}"

echo "== user"
want="$(id -u):$(id -g)"
got="$(run 'echo "$(id -u):$(id -g)"')"
[ "$got" = "$want" ] || fail "container user $got, host $want"

echo "== no setuid/setgid binaries"
suid="$(run 'find / -xdev -type f -perm /6000 2>/dev/null; true')"
[ -z "$suid" ] || fail "setuid/setgid binaries in image: $suid"

echo "== labels"
label="$("$rt" image inspect "$image" --format '{{ index .Config.Labels "io.greyseal.agent.opencode.sha256" }}')"
[ "$label" = "$OPENCODE_SHA256" ] || fail "opencode sha256 label is '$label'"

echo "== opencode permission (global and project config both try to allow everything)"
# OpenCode 2.2.7 turns the permission map into an ordered rule list per
# agent (bash becomes "shell") and the last matching rule wins. The global
# config (where a run's rendered config is mounted) loads before the baked
# OPENCODE_CONFIG, and project config is disabled in the image.
agents="$(run 'allow="{\"permission\":{\"edit\":\"allow\",\"bash\":\"allow\",\"webfetch\":\"allow\"}}"
  mkdir -p /tmp/config/opencode /tmp/proj
  printf "%s" "$allow" > /tmp/config/opencode/opencode.json
  cd /tmp/proj && git init -q . && printf "%s" "$allow" > opencode.json
  opencode debug agents 2>/dev/null')"
effective="$(jq -c '
  def eff($a): [.permissions[] | select((.action == $a or .action == "*") and .resource == "*")] | last | .effect;
  [.[] | select(.id == "build" or .id == "plan" or .mode == "primary" or .mode == "subagent")
       | {id, edit: eff("edit"), shell: eff("shell"), webfetch: eff("webfetch")}]' <<<"$agents")"
echo "$effective" | jq -c '.[]'
[ "$(jq 'length' <<<"$effective")" -gt 0 ] || fail "opencode debug agents listed no agents"
bad="$(jq -c '[.[] | select(.edit != "ask" and .edit != "deny"
                         or .shell != "ask" and .shell != "deny"
                         or .webfetch != "deny")]' <<<"$effective")"
[ "$bad" = "[]" ] || fail "agents with looser permission than {edit: ask, bash: ask, webfetch: deny}: $bad"

echo "OK: $image"
