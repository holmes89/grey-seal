#!/usr/bin/env bash
# Runs the ACP spike scenarios. Usage: ./run.sh [qwen3-8b|litellm|qwen-dev|all]
# Logs land in runs/<scenario>.jsonl (+ .agent.log, .mcp.log).
set -euo pipefail
cd "$(dirname "$0")"

mkdir -p bin runs
go build -o bin/acp-spike .
go build -o bin/mcpstub ./mcpstub

WORK="${SPIKE_WORKDIR:-$(mktemp -d)}"
TIMEOUT="${SPIKE_TIMEOUT:-25m}"

run() { # name config
  ./bin/acp-spike -opencode-config "$2" -mcp-stub bin/mcpstub \
    -log "runs/$1.jsonl" -workdir "$WORK" -timeout "$TIMEOUT"
}

litellm_env() {
  # LiteLLM only listens on the docker network. The master key is read from
  # the container into this process's environment; it is never printed or
  # written to disk, and the JSONL recorder scrubs *KEY*/*TOKEN* values.
  local c="${LITELLM_CONTAINER:-joelholmeshaus-litellm-1}"
  local ip
  ip=$(docker inspect "$c" --format '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' | awk '{print $1}')
  export LITELLM_BASE_URL="http://${ip}:4000/v1"
  LITELLM_API_KEY=$(docker exec "$c" printenv LITELLM_MASTER_KEY)
  export LITELLM_API_KEY
}

case "${1:-all}" in
  qwen3-8b) run qwen3-8b configs/qwen3-8b.json ;;
  qwen-dev) run qwen-dev configs/qwen-dev.json ;;
  litellm)  litellm_env; run litellm-qwen-coder configs/litellm-qwen-coder.json ;;
  all)
    run qwen3-8b configs/qwen3-8b.json
    (litellm_env; run litellm-qwen-coder configs/litellm-qwen-coder.json)
    ;;
  *) echo "unknown scenario: $1" >&2; exit 2 ;;
esac
