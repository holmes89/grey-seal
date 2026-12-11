# ACP spike: drive `opencode acp` from a Go ACP client

Throwaway code for phase 0 of the `greyseal-acp-runner` feature (Rabbit GREY-37). It is not part of Grey Seal. It has its own `go.mod`, so the root `make vet lint test` (which run on `./...`) never build it, and `lib/` is untouched. Findings are in the Narwhal spike doc `acp-opencode-spike`.

## What it does

`acp-spike` is an ACP client built on [`github.com/coder/acp-go-sdk`](https://github.com/coder/acp-go-sdk) v0.20.0. One run goes like this:

1. It creates a tiny Go repo (`go.mod`, an empty `math.go`) in a temp dir and adds a git worktree of it.
2. It starts `opencode acp --print-logs --log-level debug` as a child process, with its working directory set to that worktree. `OPENCODE_CONFIG` points at a config in `configs/` to pick the model.
3. It sends `initialize`, advertising `fs.readTextFile`, `fs.writeTextFile` and `terminal`.
4. It sends `session/new` with `cwd` set to the worktree and one stdio MCP server, `bin/mcpstub`. The stub exposes a single tool, `spike_ping`, and logs every MCP method it receives.
5. It sends one `session/prompt`. By default the prompt asks for `Add` with a table test, a Gherkin file at `features/add.feature`, `go test ./...`, and one `spike_ping` call.
6. It answers the agent's requests:
   - `fs/read_text_file`: logged, then a real read. Paths outside the worktree are refused.
   - `fs/write_text_file`: logged, then a real write. **Writes under any `features/` directory or to `*.feature` files are refused** with JSON-RPC error `-32001`.
   - `session/request_permission`: logs all options with their kinds, then picks the `allow_once` option. **If the tool call's locations or raw input name a protected path, it picks `reject_once` instead.** This was added after run A showed OpenCode never calls `fs/*`, which leaves permissions as the only gate.
   - `terminal/*`: runs the real command in the worktree, with a 5-minute timeout and a bounded output buffer.
7. After the prompt returns (or the timeout fires and a `session/cancel` is sent), it audits the worktree. `git status` is compared with the paths written through `fs/write_text_file`, so any file that changed without a matching write shows the agent wrote to disk itself.

Every JSON-RPC message in both directions is written to the JSONL log. Each tool call is hashed (sha256 of kind plus canonical raw input), and repeats are logged.

## Running it

Prerequisites: Go 1.26, `opencode` on `PATH` (tested with v2.2.7), Ollama on `localhost:11434`, and Docker access to the `joelholmeshaus-litellm-1` container for the LiteLLM scenario.

```bash
cd spike/acp
./run.sh qwen3-8b     # OpenCode -> ollama/qwen3:8b
./run.sh litellm      # OpenCode -> LiteLLM alias qwen-coder (qwen2.5-coder:7b)
./run.sh qwen-dev     # control: OpenCode -> ollama/qwen-dev (qwen3:4b, 16k context)
./run.sh all          # qwen3-8b then litellm
```

Environment knobs:

- `SPIKE_TIMEOUT`: prompt timeout, default `25m`. CPU inference is slow.
- `SPIKE_WORKDIR`: where temp repos go.
- `LITELLM_CONTAINER`: name of the LiteLLM container.

For the LiteLLM scenario, `run.sh` reads `LITELLM_MASTER_KEY` from the container into its own environment. The key is never printed or written to disk, and the recorder replaces any `*KEY*`, `*TOKEN*`, `*SECRET*` or `*PASSWORD*` env value with `<redacted>` if it shows up in a message.

You can also run the binary directly:

```bash
go build -o bin/acp-spike . && go build -o bin/mcpstub ./mcpstub
./bin/acp-spike -opencode-config configs/qwen3-8b.json -mcp-stub bin/mcpstub -log runs/x.jsonl -timeout 10m
./bin/acp-spike -h   # all flags, including -agent to try another ACP agent
```

## Reading the logs

Each run writes three files:

- `runs/<name>.jsonl`: the wire log.
- `runs/<name>.agent.log`: OpenCode's stderr, with debug logs.
- `runs/<name>.mcp.log`: what the MCP stub received. The file only exists if OpenCode started the stub.

Record kinds in the JSONL:

| `dir` | Meaning |
| --- | --- |
| `client->agent` | A message the client sent (`initialize`, `session/new`, `session/prompt`, `session/cancel`, responses to agent requests) |
| `agent->client` | A message the agent sent (`session/update` notifications, `fs/*`, `terminal/*`, `session/request_permission`, responses) |
| `client` | A client decision or result. The `event` field says which: `client.fs_read`, `client.fs_write`, `client.refused`, `client.permission`, `client.terminal_*`, `client.repeat_tool_call`, `client.prompt_result` (stop reason, elapsed), `client.audit`, `client.summary` (counts per method, `session/update` variant and tool kind) |

Useful one-liners:

```bash
jq -c 'select(.event=="client.summary")' runs/qwen3-8b.jsonl
jq -c 'select(.event=="client.audit")' runs/qwen3-8b.jsonl
jq -r 'select(.dir=="agent->client") | .msg.params.update.sessionUpdate // .msg.method // "response"' runs/qwen3-8b.jsonl | sort | uniq -c
jq -c 'select(.msg.params.update.sessionUpdate=="tool_call") | .msg.params.update | {kind,title,rawInput}' runs/qwen3-8b.jsonl
```

## Recorded runs (`runs/`)

These are the logs behind the spike doc. Before committing, they were checked for the LiteLLM key and for `sk-`, `Bearer` and `ghp_` patterns.

| Files | Model | OpenCode permissions | Result |
| --- | --- | --- | --- |
| `handshake.jsonl` | `ollama/qwen3:8b` | default | Handshake check: `initialize` and `session/new` succeeded, then the 4-minute cap hit before any output |
| `qwen3-8b-allow-all.*` | `ollama/qwen3:8b` | default (allow everything) | `end_turn` after 18m. 3 writes and `go test` through OpenCode's own tools, `features/add.feature` written to disk |
| `litellm-qwen-coder.*` | `litellm/qwen-coder` | `ask` | `end_turn` after 1m. No tool calls; code printed as text (prompt truncated to about 2k tokens) |
| `qwen3-8b.*` | `ollama/qwen3:8b` | `ask` | 4 permission requests. The protected write was rejected, then the turn ended with `cancelled` |
| `qwen-dev.*` | `ollama/qwen-dev` (16k context) | `ask` | 5 tool calls one at a time (3 glob, 2 write after allow-once). Hit the 20m cap before the feature file and `go test` |

The configs in `configs/` set `permission` to `ask` for edit and bash. Run A (`qwen3-8b-allow-all`) ran before that line was added.

## Known limits

- Ollama 0.32 ignores `num_ctx` on its OpenAI-compatible endpoint. Models without a Modelfile context setting (`qwen3:8b`, `qwen2.5-coder:7b`, and so `qwen-coder` through LiteLLM) are therefore loaded with the default 4096-token context, well below what OpenCode's system prompt and tool definitions need. `qwen-dev` has `num_ctx 16384` in its Modelfile and serves as the control. The LiteLLM route was worse still: about 2050 input tokens reached the model.
- The loop guard only logs repeats. It does not cancel.
- OpenCode's global config (`~/.config/opencode`) still merges in, so its custom agents show up as session modes.
